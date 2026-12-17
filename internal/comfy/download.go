package comfy

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Lord-ZuzurNC/AIvalon/internal/procgroup"
)

type realRunner struct{}

func (realRunner) Run(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = procgroup.SysProcAttr()
	cmd.Cancel = func() error {
		procgroup.Kill(cmd.Process)
		return nil
	}
	cmd.Env = append(cmd.Environ(), env...)
	log, err := os.OpenFile(filepath.Join(dir, "comfyui.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s (see comfyui.log): %w", filepath.Base(name), err)
	}
	return nil
}

func allowedDownload(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	switch u.Hostname() {
	case "github.com":
		return strings.HasPrefix(u.Path, "/astral-sh/uv/releases/download/")
	case "api.github.com":
		return strings.HasPrefix(u.Path, "/repos/Comfy-Org/ComfyUI/zipball/")
	case "huggingface.co", "download.pytorch.org", "stable.repo.amd.com":
		return true
	}
	return false
}

func allowRedirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	if len(via) < 10 && u.Scheme == "https" && u.User == nil && u.Port() == "" {
		origin := via[0].URL.Hostname()
		host := u.Hostname()
		if (host == origin && allowedDownload(u)) ||
			(origin == "github.com" && host == "release-assets.githubusercontent.com") ||
			(origin == "api.github.com" && host == "codeload.github.com" && strings.HasPrefix(u.Path, "/Comfy-Org/ComfyUI/")) ||
			(origin == "huggingface.co" && huggingFaceCDN(host)) {
			return nil
		}
	}
	return errors.New("download redirect is outside the allowed origins")
}

// huggingFaceCDN: Hugging Face serves files from its own CDN hosts (xet, LFS);
// the sha256 check still guards what is written.
func huggingFaceCDN(host string) bool {
	return host == "cdn-lfs.huggingface.co" || strings.HasSuffix(host, ".cdn-lfs.huggingface.co") || strings.HasSuffix(host, ".hf.co")
}

func (realRunner) Download(ctx context.Context, rawURL, dest, checksum string, progress func(int64, int64)) error {
	u, err := url.Parse(rawURL)
	if err != nil || !allowedDownload(u) {
		return errors.New("download URL is outside the allowed origins")
	}
	if checksum != "" && fileMatches(dest, checksum) {
		return nil
	}
	part := dest + ".part"
	if checksum != "" && fileMatches(part, checksum) {
		return os.Rename(part, dest)
	}
	var offset int64
	if info, err := os.Stat(part); err == nil {
		offset = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	client := &http.Client{CheckRedirect: allowRedirect}
	if err := downloadPart(ctx, client, rawURL, part, offset, progress); err != nil {
		return err
	}
	if checksum != "" && !fileMatches(part, checksum) {
		return errors.Join(errors.New("download SHA-256 mismatch"), os.Remove(part))
	}
	return os.Rename(part, dest)
}

func downloadPart(ctx context.Context, client *http.Client, url, part string, offset int64, progress func(int64, int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	total := resp.ContentLength
	switch {
	case resp.StatusCode == http.StatusOK:
		offset = 0
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		start, end, size := int64(-1), int64(-1), int64(-1)
		value := resp.Header.Get("Content-Range")
		n, err := fmt.Sscanf(value, "bytes %d-%d/%d", &start, &end, &size)
		if err != nil || n != 3 || start != offset || end < start || end != size-1 ||
			(resp.ContentLength >= 0 && resp.ContentLength != size-offset) {
			return errors.New("invalid Content-Range for download resume")
		}
		total = size
		flags = os.O_WRONLY | os.O_APPEND
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
		// With no digest, an exact size still cannot distinguish completion from
		// a stale partial file. Restart the download.
		return downloadPart(ctx, client, url, part, 0, progress)
	default:
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(part, flags, 0600)
	if err != nil {
		return err
	}
	writer := io.Writer(f)
	if progress != nil {
		progress(offset, total)
		writer = &downloadWriter{Writer: f, done: offset, total: total, progress: progress}
	}
	written, copyErr := io.Copy(writer, resp.Body)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return err
	}
	if total >= 0 && written != total-offset {
		return io.ErrUnexpectedEOF
	}
	return nil
}

type downloadWriter struct {
	io.Writer
	done, total int64
	progress    func(int64, int64)
}

func (w *downloadWriter) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	w.done += int64(n)
	w.progress(w.done, w.total)
	return n, err
}

func fileMatches(path, checksum string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	hash := sha256.New()
	_, err = io.Copy(hash, f)
	return err == nil && strings.EqualFold(fmt.Sprintf("%x", hash.Sum(nil)), checksum)
}

func unpack(archive, dest string) error {
	dir, err := os.MkdirTemp(filepath.Dir(dest), ".unpack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	if strings.HasSuffix(archive, ".zip") {
		err = unpackZip(root, archive)
	} else {
		err = unpackTar(root, archive)
	}
	if err := errors.Join(err, root.Close()); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	source := dir
	if len(entries) == 1 && entries[0].IsDir() {
		source = filepath.Join(dir, entries[0].Name())
	}
	// The step may be retried if the files were published before state was saved.
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.Rename(source, dest); err != nil {
		return err
	}
	return os.Remove(archive)
}

func unpackZip(root *os.Root, archive string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, entry := range z.File {
		if entry.FileInfo().IsDir() {
			if err := unpackDir(root, entry.Name); err != nil {
				return err
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return fmt.Errorf("invalid zip entry %q", entry.Name)
		}
		in, err := entry.Open()
		if err != nil {
			return err
		}
		if err := errors.Join(unpackFile(root, entry.Name, entry.Mode(), in), in.Close()); err != nil {
			return err
		}
	}
	return nil
}

func unpackTar(root *os.Root, archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		case h.Typeflag == tar.TypeDir:
			if err := unpackDir(root, h.Name); err != nil {
				return err
			}
		case h.Typeflag != tar.TypeReg:
			return fmt.Errorf("invalid tar entry %q", h.Name)
		default:
			if err := unpackFile(root, h.Name, h.FileInfo().Mode(), tr); err != nil {
				return err
			}
		}
	}
}

func unpackDir(root *os.Root, entry string) error {
	path, err := filepath.Localize(strings.TrimSuffix(entry, "/"))
	if err != nil {
		return fmt.Errorf("invalid archive path %q: %w", entry, err)
	}
	return root.MkdirAll(path, 0700)
}

func unpackFile(root *os.Root, entry string, mode os.FileMode, contents io.Reader) error {
	path, err := filepath.Localize(entry)
	if err != nil || path == "." {
		return fmt.Errorf("invalid archive path %q", entry)
	}
	if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|mode&0100)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, contents)
	return errors.Join(err, f.Close())
}
