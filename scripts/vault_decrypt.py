#!/usr/bin/env python3
"""vault_decrypt.py — standalone decryptor for AIvalon's vault-encrypted
files (web/static/uploads/vault/...). No AIvalon code needed, no
server needed to be running: just this script, your passphrase, and the
aivalon.db file (to read the non-secret salt). Passphrase vaults only:
any other salt format (including old PIN vaults) is refused.

It decrypts vault FILES only. Vaulted chat text sealed inside
aivalon.db (titles, summaries, messages) is not handled here: take the
chat out of the vault in AIvalon to get it back as plaintext.

Matches internal/web/vault_crypto.go exactly:
  - salt "pbkdf2-sha256$<iterations>$<hex>", 600000..6000000 iterations,
    even-length hex of at least 16 bytes
  - master = PBKDF2-HMAC-SHA256(NFC(passphrase), salt, iterations, 32)
  - key    = HMAC-SHA256(master, "aivalon-vault-enc")
  - file = 12-byte random nonce || AES-256-GCM(key, nonce, plaintext)

Usage
-----
Decrypt one file:
    python3 vault_decrypt.py --db aivalon.db --in path/to/5.png.enc --out 5.png

Decrypt everything under web/static/uploads/vault/ into a folder:
    python3 vault_decrypt.py --db aivalon.db --all web/static/uploads/vault --out-dir decrypted/

The passphrase is asked for interactively (hidden input) — never
pass it as a command-line argument, that leaves it sitting in your shell
history.

Setup (one-time)
-----------------
Linux:
    python3 -m pip install --user cryptography

Windows (PowerShell or cmd):
    py -m pip install --user cryptography
"""
import argparse
import getpass
import hashlib
import hmac
import re
import sqlite3
import sys
import unicodedata
from pathlib import Path

NONCE_SIZE = 12
KDF_PREFIX = "pbkdf2-sha256$"
# Same rules as vaultKDFIterationsOf in internal/web/vault_crypto.go:
# strconv.Atoi-style integer, 600k..10x600k iterations, hex.DecodeString salt >= 16 bytes.
KDF_MIN_ITERATIONS = 600_000
KDF_MAX_ITERATIONS = 10 * KDF_MIN_ITERATIONS
MIN_SALT_BYTES = 16
SALT_RE = re.compile(r"pbkdf2-sha256\$([+-]?[0-9]+)\$((?:[0-9a-fA-F]{2})+)")


def read_salt(db_path: str) -> str:
    con = sqlite3.connect(db_path)
    try:
        row = con.execute("SELECT pin_salt FROM vault WHERE id = 1").fetchone()
    finally:
        con.close()
    if not row:
        sys.exit(f"No vault configured in {db_path} (no row in the 'vault' table).")
    return row[0]


def kdf_iterations(salt):
    """Iteration count of a valid passphrase salt, else None."""
    m = SALT_RE.fullmatch(salt) if isinstance(salt, str) else None
    if m is None or len(m.group(2)) // 2 < MIN_SALT_BYTES:
        return None
    iterations = int(m.group(1))
    return iterations if KDF_MIN_ITERATIONS <= iterations <= KDF_MAX_ITERATIONS else None


def is_passphrase_salt(salt: str) -> bool:
    return kdf_iterations(salt) is not None


def derive_key(salt: str, secret: str) -> bytes:
    iterations = kdf_iterations(salt)
    if iterations is None:
        raise ValueError("unsupported vault salt format (only passphrase vaults are supported)")
    passphrase = unicodedata.normalize("NFC", secret).encode("utf-8")
    master = hashlib.pbkdf2_hmac("sha256", passphrase, salt.encode("utf-8"), iterations, 32)
    return hmac.new(master, b"aivalon-vault-enc", "sha256").digest()


def decrypt_bytes(key: bytes, data: bytes) -> bytes:
    try:
        from cryptography.hazmat.primitives.ciphers.aead import AESGCM
    except ImportError:
        sys.exit(
            "Missing dependency 'cryptography'. Install it with:\n"
            "  Linux:   python3 -m pip install --user cryptography\n"
            "  Windows: py -m pip install --user cryptography"
        )
    if len(data) < NONCE_SIZE:
        raise ValueError("file too short to contain a nonce")
    nonce, ciphertext = data[:NONCE_SIZE], data[NONCE_SIZE:]
    return AESGCM(key).decrypt(nonce, ciphertext, None)


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--db", required=True, help="path to aivalon.db (read-only, just for the salt)")
    group = p.add_mutually_exclusive_group(required=True)
    group.add_argument("--in", dest="infile", help="one .enc file to decrypt")
    group.add_argument("--all", dest="all_dir", help="decrypt every .enc file under this directory")
    p.add_argument("--out", help="output file path (with --in)")
    p.add_argument("--out-dir", help="output directory (with --all)")
    args = p.parse_args()

    if args.infile and not args.out:
        sys.exit("--in requires --out")
    if args.all_dir and not args.out_dir:
        sys.exit("--all requires --out-dir")

    salt = read_salt(args.db)
    if not is_passphrase_salt(salt):
        sys.exit("Unsupported vault format: only passphrase vaults can be decrypted (old PIN vaults are not supported).")
    key = derive_key(salt, getpass.getpass("Vault passphrase: "))

    if args.infile:
        data = Path(args.infile).read_bytes()
        try:
            plaintext = decrypt_bytes(key, data)
        except Exception as e:
            sys.exit(f"Decryption failed (wrong passphrase, or not a vault file?): {e}")
        Path(args.out).write_bytes(plaintext)
        print(f"Wrote {args.out} ({len(plaintext)} bytes)")
        return

    src_root = Path(args.all_dir)
    out_root = Path(args.out_dir)
    count, failed = 0, 0
    for enc_path in src_root.rglob("*.enc"):
        rel = enc_path.relative_to(src_root)
        dest = out_root / rel.with_suffix("")  # strip the trailing .enc
        dest.parent.mkdir(parents=True, exist_ok=True)
        try:
            plaintext = decrypt_bytes(key, enc_path.read_bytes())
        except Exception as e:
            print(f"  SKIP {rel}: {e}")
            failed += 1
            continue
        dest.write_bytes(plaintext)
        print(f"  OK   {rel} -> {dest}")
        count += 1
    print(f"\nDecrypted {count} file(s), {failed} failed.")


if __name__ == "__main__":
    main()
