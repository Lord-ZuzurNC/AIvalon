#!/usr/bin/env bash
# AIvalon local AIO installer (Linux x64): llama.cpp CPU build + Qwen2.5-3B model + launcher.
# Needs: bash, curl, tar, sha256sum.
set -euo pipefail

# Every download is pinned and checked against its SHA-256 before use. A malformed pin stops the
# installer before it downloads anything. Keep LLAMA_TAG and the model pins equal in windows_install.ps1.
LLAMA_TAG="b13676"
# SHA-256 of llama-$LLAMA_TAG-bin-ubuntu-x64.tar.gz (GitHub release asset digest).
LLAMA_SHA256="55060ec79e0ce19770823ed26b69c383c39816e29a77f229464621f99cc2780c"
# Hugging Face commit of bartowski/Qwen2.5-3B-Instruct-GGUF.
MODEL_REVISION="f302c64a2269a69fb27b2f9473b362f5bb8e78d8"
# SHA-256 (LFS oid) of $MODEL_FILE at $MODEL_REVISION; the file is 1929903264 bytes.
MODEL_SHA256="9c9f56a391a3abbd5b89d0245bf6106081bcc3173119d4229235dd9d23253f94"
MODEL_FILE="Qwen2.5-3B-Instruct-Q4_K_M.gguf"
LLAMA_ASSET="llama-$LLAMA_TAG-bin-ubuntu-x64.tar.gz"
LLAMA_URL="https://github.com/ggml-org/llama.cpp/releases/download/$LLAMA_TAG/$LLAMA_ASSET"
MODEL_URL="https://huggingface.co/bartowski/Qwen2.5-3B-Instruct-GGUF/resolve/$MODEL_REVISION/$MODEL_FILE"
# The AIvalon archive itself isn't a GitHub Release asset — it's committed
# straight into the repo's /dist/ and served via raw.githubusercontent.com,
# pinned to this tag so it matches whatever linux_install.sh version is running.
AIVALON_TAG="v0.5.2-beta.1"
# SHA-256 of dist/aivalon-linux-x64.tar.gz at $AIVALON_TAG; TestInstallerPins checks it against dist/.
AIVALON_SHA256="c83ffdf5a05c0782aeca9b5acaa1a00f052452f64ae33e30cc96f8bbacae116b"
AIVALON_URL="https://raw.githubusercontent.com/Lord-ZuzurNC/AIvalon/$AIVALON_TAG/dist/aivalon-linux-x64.tar.gz"

step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nERROR: %s\nInstall NOT complete.\n' "$*" >&2; exit 1; }
sha256_hex() { local s; s="$(sha256sum <"$1")" || return 1; printf '%s' "${s%% *}"; }
# Deletes the file on mismatch, so a re-run downloads it again.
verify() {
  local got
  got="$(sha256_hex "$1")" || die "Cannot compute the SHA-256 of $1."
  [[ "$got" == "$2" ]] || { rm -f "$1"; die "SHA-256 mismatch for ${1##*/}: got $got, expected $2. The file was deleted."; }
}

for cmd in curl tar find sha256sum; do
  command -v "$cmd" >/dev/null 2>&1 || die "'$cmd' is required but not installed."
done
for pin in LLAMA_SHA256 MODEL_SHA256 AIVALON_SHA256; do
  [[ "${!pin}" =~ ^[0-9a-f]{64}$ ]] || die "$pin is not set in this installer, so it cannot verify its downloads."
done
[[ "$MODEL_REVISION" =~ ^[0-9a-f]{40}$ ]] || die "MODEL_REVISION is not set in this installer."

# 1. Install directory
default_dir="$HOME/.local/share/aivalon"
read -r -p "Install directory [$default_dir]: " INSTALL_DIR || INSTALL_DIR=""
INSTALL_DIR="${INSTALL_DIR:-$default_dir}"
INSTALL_DIR="${INSTALL_DIR/#\~/$HOME}"
mkdir -p "$INSTALL_DIR" 2>/dev/null || die "Cannot create '$INSTALL_DIR' (permission denied?)."
[[ -w "$INSTALL_DIR" ]] || die "No write permission to '$INSTALL_DIR'."
INSTALL_DIR="$(cd "$INSTALL_DIR" && pwd)"
echo "Installing into: $INSTALL_DIR"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

# 2-3. Download, verify, then extract llama.cpp (to a stage first, so a failure leaves any old install intact)
ASSET_NAME="$LLAMA_ASSET"
step "Downloading llama.cpp $LLAMA_TAG"
curl -fL --progress-bar -o "$TMP_DIR/$ASSET_NAME" "$LLAMA_URL" || die "Download of $LLAMA_URL failed."
verify "$TMP_DIR/$ASSET_NAME" "$LLAMA_SHA256"

step "Extracting into $INSTALL_DIR/llama.cpp"
# Unique stage on the install volume: the swaps below are same-filesystem renames.
STAGE_DIR="$(mktemp -d "$INSTALL_DIR/.llama.cpp.stage.XXXXXX")" || die "Cannot create a staging directory in $INSTALL_DIR."
# Never deletes $STAGE_DIR/old: it goes only after a successful swap, so an interrupt keeps it.
trap 'rm -rf "$TMP_DIR" "$STAGE_DIR/new"; rmdir "$STAGE_DIR" 2>/dev/null || true' EXIT
mkdir "$STAGE_DIR/new"
tar -xzf "$TMP_DIR/$ASSET_NAME" -C "$STAGE_DIR/new" || die "Extraction of $ASSET_NAME failed. Previous llama.cpp left intact."
staged_bin="$(find "$STAGE_DIR/new" -type f -name llama-server | head -n1)"
[[ -n "$staged_bin" && -s "$staged_bin" ]] \
  || die "llama-server not found inside $ASSET_NAME (archive layout changed?). Previous llama.cpp left intact."
chmod +x "$staged_bin" && [[ -x "$staged_bin" ]] || die "Cannot make $staged_bin executable. Previous llama.cpp left intact."

if [[ -e "$INSTALL_DIR/llama.cpp" ]]; then
  mv "$INSTALL_DIR/llama.cpp" "$STAGE_DIR/old" || die "Could not move the previous llama.cpp aside; it was left in place."
fi
if ! mv "$STAGE_DIR/new" "$INSTALL_DIR/llama.cpp"; then
  if [[ -e "$STAGE_DIR/old" ]] && ! mv "$STAGE_DIR/old" "$INSTALL_DIR/llama.cpp"; then
    die "Could not install llama.cpp nor restore the previous one; it is saved at $STAGE_DIR/old."
  fi
  die "Could not move llama.cpp into $INSTALL_DIR. Previous llama.cpp restored."
fi
rm -rf "$STAGE_DIR/old"
LLAMA_BIN="$INSTALL_DIR/llama.cpp/${staged_bin#"$STAGE_DIR/new/"}"
echo "llama-server: $LLAMA_BIN"

# 3b. AIvalon release (binary + web/)
step "Installing AIvalon $AIVALON_TAG"
version_file="$INSTALL_DIR/VERSION"
if [[ -x "$INSTALL_DIR/aivalon" && -d "$INSTALL_DIR/web" &&
      -f "$version_file" && "$(<"$version_file")" == "$AIVALON_TAG" ]]; then
  echo "Already at $AIVALON_TAG, skipping."
else
  curl -fL --progress-bar -o "$TMP_DIR/aivalon.tar.gz" "$AIVALON_URL" || die "Download of $AIVALON_URL failed."
  verify "$TMP_DIR/aivalon.tar.gz" "$AIVALON_SHA256"
  mkdir -p "$TMP_DIR/aivalon"
  tar -xzf "$TMP_DIR/aivalon.tar.gz" -C "$TMP_DIR/aivalon" || die "Extraction of ${AIVALON_URL##*/} failed."
  # Accept both a flat archive and one wrapped in a single top-level folder.
  app_src="$(find "$TMP_DIR/aivalon" -maxdepth 2 -type f -name aivalon | head -n1)"
  app_src="${app_src%/*}"
  [[ -n "$app_src" && -d "$app_src/web" ]] || die "aivalon binary or web/ not found inside ${AIVALON_URL##*/} (archive layout changed?)."
  # Update bundled assets in place and leave the installed uploads tree alone.
  rm -rf "$app_src/web/static/uploads"
  rm -f "$version_file"
  mkdir -p "$INSTALL_DIR/web"
  cp -a "$app_src/web/." "$INSTALL_DIR/web/" || die "Could not update web assets in $INSTALL_DIR."
  chmod +x "$app_src/aivalon"
  mv -f "$app_src/aivalon" "$INSTALL_DIR/aivalon" || die "Could not install AIvalon into $INSTALL_DIR."
  printf '%s\n' "$AIVALON_TAG" >"$version_file"
fi

# 4. Model (resumable: partial download kept as .part)
step "Downloading model $MODEL_FILE (~2 GB, resumable)"
mkdir -p "$INSTALL_DIR/models"
model_path="$INSTALL_DIR/models/$MODEL_FILE"
if [[ -f "$model_path" && "$(sha256_hex "$model_path")" == "$MODEL_SHA256" ]]; then
  echo "Already present and verified, skipping."
else
  # A mismatching existing model stays in place until the new download is verified.
  [[ -f "$model_path" ]] && echo "The existing model does not match the pinned SHA-256; downloading it again."
  curl -fL -C - --progress-bar -o "$model_path.part" "$MODEL_URL" \
    || die "Model download failed. Re-run the installer to resume."
  verify "$model_path.part" "$MODEL_SHA256"
  mv -f "$model_path.part" "$model_path"
fi

# 5. Launcher
step "Writing launcher $INSTALL_DIR/run-aivalon.sh"
launcher="$INSTALL_DIR/run-aivalon.sh"
{
  echo '#!/usr/bin/env bash'
  echo 'set -euo pipefail'
  printf 'INSTALL_DIR=%q\n' "$INSTALL_DIR"
  printf 'export AIVALON_LLAMA_BIN=%q\n' "$LLAMA_BIN"
  printf 'export AIVALON_LLAMA_MODELS_DIR=%q\n' "$INSTALL_DIR/models"
  echo 'export AIVALON_ADDR=127.0.0.1:4140'
  printf 'export AIVALON_DB=%q\n' "$INSTALL_DIR/aivalon.db"
  cat <<'EOF'
export AIVALON_OPEN_BROWSER="${AIVALON_OPEN_BROWSER-1}"
if [[ ! -x "$INSTALL_DIR/aivalon" ]]; then
  msg="AIvalon binary missing at $INSTALL_DIR/aivalon: the install is incomplete or damaged. Re-run the AIvalon installer."
  echo "ERROR: $msg" >&2
  if command -v notify-send >/dev/null 2>&1; then
    notify-send "AIvalon" "$msg" || true
  fi
  exit 1
fi
if command -v notify-send >/dev/null 2>&1; then
  notify-send "AIvalon is starting..." || true
fi
cd "$INSTALL_DIR"  # aivalon resolves web/static relative to the working directory
exec "$INSTALL_DIR/aivalon" "$@"
EOF
} >"$launcher" || die "Could not write $launcher."
chmod +x "$launcher"

# Put the configured launcher on PATH via a shim.
bin_dir="$HOME/.local/bin"
mkdir -p "$bin_dir"
{
  echo '#!/usr/bin/env bash'
  printf 'exec %q "$@"\n' "$launcher"
} >"$bin_dir/aivalon"
chmod +x "$bin_dir/aivalon"
if [[ ":${PATH:-}:" != *":$bin_dir:"* ]]; then
  printf 'Warning: add %s to PATH to use the aivalon command.\n' "$bin_dir" >&2
fi

# 6. Optional desktop entry
read -r -p "Create a desktop menu shortcut? [y/N]: " ans || ans=""
if [[ "$ans" =~ ^[Yy]$ ]]; then
  apps="$HOME/.local/share/applications"
  mkdir -p "$apps" || die "Cannot create $apps."
  cat >"$apps/aivalon.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=AIvalon
Comment=Local AI roleplay
Exec="$launcher"
Path=$INSTALL_DIR
Terminal=false
Categories=Game;
EOF
  chmod +x "$apps/aivalon.desktop"
  echo "Shortcut: $apps/aivalon.desktop"
fi

step "Done"
echo "Run aivalon or launch $launcher. Your browser will open automatically."
