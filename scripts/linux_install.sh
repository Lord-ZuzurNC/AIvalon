#!/usr/bin/env bash
# AIvalon local AIO installer (Linux x64): llama.cpp (NVIDIA CUDA, AMD Vulkan, Intel SYCL or CPU
# build, picked from the hardware) + roleplay model + launcher.
# Needs: bash, curl, tar, sha256sum, timeout, sort.
set -euo pipefail

# Every download is pinned and checked against its SHA-256 before use. A malformed pin stops the
# installer before it downloads anything. Keep LLAMA_TAG and the model pins equal in windows_install.ps1.
LLAMA_TAG="b13710"
# SHA-256 of the llama.cpp $LLAMA_TAG release assets (GitHub release asset digests).
# llama-$LLAMA_TAG-bin-ubuntu-x64.tar.gz (CPU, the fallback)
LLAMA_SHA256="6ba5cdcfdaba4168a839c376a87619314eaa0fa2722d8e2653572556d8387c1c"
# llama-$LLAMA_TAG-bin-ubuntu-cuda-12.8-x64.tar.gz and its cudart-llama-$LLAMA_TAG-bin-ubuntu-cuda-12.8-x64.tar.gz
LLAMA_CUDA_SHA256="9a5cfdffc0db01695cebe2f8ee542669d8c8c75b01cdebcfb7ecf897e942d02e"
LLAMA_CUDART_SHA256="a2ad746f9e1b88e04dd6475ec2ef0d6c4e1081f050da7c9b47810caaa1469dda"
# llama-$LLAMA_TAG-bin-ubuntu-vulkan-x64.tar.gz (AMD: there is no official ROCm Linux build)
LLAMA_VULKAN_SHA256="1dd42dd0b69bb98b264485ddcdd2b4c800de9323a975dc24252cf1055b9cc411"
# llama-$LLAMA_TAG-bin-ubuntu-sycl-fp16-x64.tar.gz (Intel)
LLAMA_SYCL_SHA256="af328d0bb2baa1625e6bceab1ef7e49f10c57953f8759adb8c931f95f7922894"
# Oldest Linux NVIDIA driver that supports CUDA 12.8.
CUDA_MIN_DRIVER="570.26"
# PCI vendor IDs of the GPUs, read to pick the AMD and Intel builds.
GPU_VENDOR_FILES="/sys/class/drm/card*/device/vendor"
# Hugging Face commit of mradermacher/qwen-4b-2507-rp-mahou-GGUF, the model of new installs.
MODEL_REVISION="bf248fe3d0fff5bf834544edb874517664fc7a65"
# SHA-256 (LFS oid) of $MODEL_FILE at $MODEL_REVISION; the file is 2497280128 bytes.
MODEL_SHA256="f7e4c4619e5db55fe738fe8f9f511adb50540141225cd88afb5c58e7e1c9fe99"
MODEL_FILE="qwen-4b-2507-rp-mahou.Q4_K_M.gguf"
MODEL_SIZE="~2.5 GB"
# Hugging Face commit of bartowski/Qwen2.5-3B-Instruct-GGUF, kept by installs that already have it.
LEGACY_MODEL_REVISION="f302c64a2269a69fb27b2f9473b362f5bb8e78d8"
# SHA-256 (LFS oid) of $LEGACY_MODEL_FILE at $LEGACY_MODEL_REVISION; the file is 1929903264 bytes.
LEGACY_MODEL_SHA256="9c9f56a391a3abbd5b89d0245bf6106081bcc3173119d4229235dd9d23253f94"
LEGACY_MODEL_FILE="Qwen2.5-3B-Instruct-Q4_K_M.gguf"
LLAMA_BASE_URL="https://github.com/ggml-org/llama.cpp/releases/download/$LLAMA_TAG"
MODEL_URL="https://huggingface.co/mradermacher/qwen-4b-2507-rp-mahou-GGUF/resolve/$MODEL_REVISION/$MODEL_FILE"
LEGACY_MODEL_URL="https://huggingface.co/bartowski/Qwen2.5-3B-Instruct-GGUF/resolve/$LEGACY_MODEL_REVISION/$LEGACY_MODEL_FILE"
# The AIvalon archive itself isn't a GitHub Release asset — it's committed
# straight into the repo's /dist/ and served via raw.githubusercontent.com,
# pinned to this tag so it matches whatever linux_install.sh version is running.
AIVALON_TAG="v0.5.2-beta.2"
# SHA-256 of dist/aivalon-linux-x64.tar.gz at $AIVALON_TAG; TestInstallerPins checks it against dist/.
AIVALON_SHA256="844c4ee71a9f9eeff06561e3bbc645ad3f9d5519e5435266a49f6571b552404f"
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

for cmd in curl tar find sha256sum timeout sort; do
  command -v "$cmd" >/dev/null 2>&1 || die "'$cmd' is required but not installed."
done
[[ "$(uname -m)" == x86_64 ]] || die "This installer supports Linux x86_64 only."
for pin in LLAMA_SHA256 LLAMA_CUDA_SHA256 LLAMA_CUDART_SHA256 LLAMA_VULKAN_SHA256 LLAMA_SYCL_SHA256 MODEL_SHA256 LEGACY_MODEL_SHA256 AIVALON_SHA256; do
  [[ "${!pin}" =~ ^[0-9a-f]{64}$ ]] || die "$pin is not set in this installer, so it cannot verify its downloads."
done
for pin in MODEL_REVISION LEGACY_MODEL_REVISION; do
  [[ "${!pin}" =~ ^[0-9a-f]{40}$ ]] || die "$pin is not set in this installer."
done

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

# 2-3. Pick a llama.cpp build, then download, verify and test it in a stage, so a failure leaves
# any old install intact. Unique stage on the install volume: the swaps below are same-filesystem
# renames, and the large GPU archives stay off a RAM-backed /tmp.
STAGE_DIR="$(mktemp -d "$INSTALL_DIR/.llama.cpp.stage.XXXXXX")" || die "Cannot create a staging directory in $INSTALL_DIR."
# Never deletes $STAGE_DIR/old: it goes only after a successful swap, so an interrupt keeps it.
trap 'rm -rf "$TMP_DIR" "$STAGE_DIR/new" "$STAGE_DIR/dl"; rmdir "$STAGE_DIR" 2>/dev/null || true' EXIT

version_ge() { [[ "$(printf '%s\n' "$2" "$1" | sort -V | head -n1)" == "$2" ]]; }
has_gpu_vendor() {
  local f
  for f in $GPU_VENDOR_FILES; do
    [[ -r "$f" && "$(<"$f")" == "$1" ]] && return 0
  done
  return 1
}
# Device-name prefix printed by --list-devices ("-" for none), then asset/SHA-256 pairs.
backend_spec() {
  case "$1" in
    cuda)   echo "CUDA llama-$LLAMA_TAG-bin-ubuntu-cuda-12.8-x64.tar.gz $LLAMA_CUDA_SHA256 cudart-llama-$LLAMA_TAG-bin-ubuntu-cuda-12.8-x64.tar.gz $LLAMA_CUDART_SHA256" ;;
    vulkan) echo "Vulkan llama-$LLAMA_TAG-bin-ubuntu-vulkan-x64.tar.gz $LLAMA_VULKAN_SHA256" ;;
    sycl)   echo "SYCL llama-$LLAMA_TAG-bin-ubuntu-sycl-fp16-x64.tar.gz $LLAMA_SYCL_SHA256" ;;
    cpu)    echo "- llama-$LLAMA_TAG-bin-ubuntu-x64.tar.gz $LLAMA_SHA256" ;;
  esac
}
# Stages one build in $STAGE_DIR/new and checks that it loads and sees its GPU. Returns 1 when the
# build is unusable here; an integrity error dies instead, as it must never fall back silently.
try_backend() {
  local name=$1 prefix=$2 asset sha dir out missing
  shift 2
  rm -rf "$STAGE_DIR/new" "$STAGE_DIR/dl"
  mkdir "$STAGE_DIR/new" "$STAGE_DIR/dl"
  while (($#)); do
    asset=$1 sha=$2
    shift 2
    step "Downloading llama.cpp $LLAMA_TAG ($name): $asset"
    curl -fL --progress-bar -o "$STAGE_DIR/dl/$asset" "$LLAMA_BASE_URL/$asset" || { echo "Download of $asset failed."; return 1; }
    verify "$STAGE_DIR/dl/$asset" "$sha"
    tar -xzf "$STAGE_DIR/dl/$asset" -C "$STAGE_DIR/new" || die "Extraction of $asset failed. Previous llama.cpp left intact."
    rm -f "$STAGE_DIR/dl/$asset"
  done
  staged_bin="$(find "$STAGE_DIR/new" -type f -name llama-server | head -n1)"
  [[ -n "$staged_bin" && -s "$staged_bin" ]] || { echo "llama-server not found inside the $name build (archive layout changed?)."; return 1; }
  chmod +x "$staged_bin" && [[ -x "$staged_bin" ]] || { echo "Cannot make $staged_bin executable."; return 1; }
  # The bin folder plus every folder holding shared libraries (the cudart archive brings its own).
  lib_dirs="${staged_bin%/*}"
  while IFS= read -r dir; do
    [[ ":$lib_dirs:" == *":$dir:"* ]] || lib_dirs+=":$dir"
  done < <(find "$STAGE_DIR/new" -name '*.so*' -printf '%h\n')
  if command -v ldd >/dev/null 2>&1; then
    missing="$(find "$STAGE_DIR/new" -type f \( -name llama-server -o -name 'libggml*.so*' \) -exec env LD_LIBRARY_PATH="$lib_dirs" ldd {} \; 2>/dev/null | grep 'not found' | sort -u || true)"
    [[ -z "$missing" ]] || { printf 'The %s build cannot load these shared libraries:\n%s\n' "$name" "$missing"; return 1; }
  fi
  out="$(LD_LIBRARY_PATH="$lib_dirs" timeout 60 "$staged_bin" --list-devices 2>&1)" \
    || { printf 'llama-server --list-devices failed for the %s build:\n%s\n' "$name" "$(tail -n 5 <<<"$out")"; return 1; }
  # Software Vulkan drivers would "work" without any GPU.
  if [[ "$prefix" != - ]] && ! grep -Eiv 'llvmpipe|lavapipe|swiftshader' <<<"$out" | grep -E "^[[:space:]]*$prefix[0-9]+:" >/dev/null; then
    echo "The $name build sees no usable $prefix GPU."
    return 1
  fi
  grep -E '^[[:space:]]*[A-Za-z]+[0-9]+:' <<<"$out" || true
}

# Prudent detection: a build is only a candidate when the hardware and driver are there for it.
backends=()
driver="$(timeout 10 nvidia-smi --query-gpu=driver_version --format=csv,noheader 2>/dev/null | head -n1 | tr -d '[:space:]')" || driver=""
if [[ "$driver" =~ ^[0-9]+(\.[0-9]+)+$ ]]; then
  if version_ge "$driver" "$CUDA_MIN_DRIVER"; then
    backends+=(cuda)
  else
    echo "NVIDIA driver $driver is older than $CUDA_MIN_DRIVER (needed for CUDA 12.8); skipping the CUDA build."
  fi
elif has_gpu_vendor 0x10de; then
  echo "NVIDIA GPU found but nvidia-smi does not answer (driver missing?); skipping the CUDA build."
fi
if has_gpu_vendor 0x1002; then backends+=(vulkan); fi
if has_gpu_vendor 0x8086; then backends+=(sycl); fi
backends+=(cpu)

for backend in "${backends[@]}"; do
  read -r -a spec <<<"$(backend_spec "$backend")"
  if try_backend "$backend" "${spec[@]}"; then
    break
  fi
  [[ "$backend" != cpu ]] || die "The CPU llama.cpp build does not run on this machine. Previous llama.cpp left intact."
  echo "Falling back from the $backend build."
done

step "Installing llama.cpp ($backend) into $INSTALL_DIR/llama.cpp"
if [[ -e "$INSTALL_DIR/llama.cpp" ]]; then
  mv "$INSTALL_DIR/llama.cpp" "$STAGE_DIR/old" || die "Could not move the previous llama.cpp aside; it was left in place."
fi
if ! mv "$STAGE_DIR/new" "$INSTALL_DIR/llama.cpp"; then
  if [[ -e "$STAGE_DIR/old" ]] && ! mv "$STAGE_DIR/old" "$INSTALL_DIR/llama.cpp"; then
    die "Could not install llama.cpp nor restore the previous one; it is saved at $STAGE_DIR/old."
  fi
  die "Could not move llama.cpp into $INSTALL_DIR. Previous llama.cpp restored."
fi
LLAMA_BIN="$INSTALL_DIR/llama.cpp/${staged_bin#"$STAGE_DIR/new/"}"
LLAMA_LIB_PATH="${lib_dirs//"$STAGE_DIR/new"/"$INSTALL_DIR/llama.cpp"}"
# Same check from its final place and with the launcher's library path, before the old one goes.
if ! LD_LIBRARY_PATH="$LLAMA_LIB_PATH" timeout 60 "$LLAMA_BIN" --list-devices >/dev/null 2>&1; then
  mv "$INSTALL_DIR/llama.cpp" "$STAGE_DIR/new" \
    && { [[ ! -e "$STAGE_DIR/old" ]] || mv "$STAGE_DIR/old" "$INSTALL_DIR/llama.cpp"; } \
    || die "The installed llama.cpp does not start and the previous one could not be restored; it is saved at $STAGE_DIR/old."
  die "The installed llama.cpp does not start from $INSTALL_DIR. Previous llama.cpp restored."
fi
rm -rf "$STAGE_DIR/old"
echo "llama-server ($backend): $LLAMA_BIN"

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
# An existing install (it has aivalon.db) with the legacy model and without the new one keeps it.
if [[ -f "$INSTALL_DIR/aivalon.db" && ! -f "$INSTALL_DIR/models/$MODEL_FILE" && -f "$INSTALL_DIR/models/$LEGACY_MODEL_FILE" ]]; then
  MODEL_FILE="$LEGACY_MODEL_FILE" MODEL_SHA256="$LEGACY_MODEL_SHA256" MODEL_URL="$LEGACY_MODEL_URL" MODEL_SIZE="~2 GB"
fi
step "Downloading model $MODEL_FILE ($MODEL_SIZE, resumable)"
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
  printf 'export LD_LIBRARY_PATH=%q"${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"\n' "$LLAMA_LIB_PATH"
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
bash -n "$launcher" || die "The generated launcher $launcher is not valid bash."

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
