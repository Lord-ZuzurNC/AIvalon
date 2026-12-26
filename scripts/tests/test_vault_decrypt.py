"""Tests for scripts/vault_decrypt.py on synthetic temporary data only.

Run: python3 -m unittest discover -s scripts/tests -p 'test_*.py'
"""
import hashlib
import hmac
import importlib.util
import os
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent.parent / "vault_decrypt.py"
spec = importlib.util.spec_from_file_location("vault_decrypt", SCRIPT)
vd = importlib.util.module_from_spec(spec)
spec.loader.exec_module(vd)

HEX16 = "00112233445566778899aabbccddeeff"
SALT = "pbkdf2-sha256$600000$" + HEX16
PASSPHRASE = "synthetic test phrase"


def make_db(path, salt):
    con = sqlite3.connect(path)
    con.execute("CREATE TABLE vault (id INTEGER PRIMARY KEY, pin_salt TEXT)")
    con.execute("INSERT INTO vault (id, pin_salt) VALUES (1, ?)", (salt,))
    con.commit()
    con.close()


class VaultDecryptTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def test_passphrase_key_derivation(self):
        master = hashlib.pbkdf2_hmac("sha256", PASSPHRASE.encode(), SALT.encode(), 600000, 32)
        want = hmac.new(master, b"aivalon-vault-enc", "sha256").digest()
        self.assertEqual(vd.derive_key(SALT, PASSPHRASE), want)

    def test_unknown_salt_formats_refused(self):
        for salt in [
            HEX16,  # old PIN vault
            "pbkdf2-sha256$abc$" + HEX16,
            "pbkdf2-sha256$0$" + HEX16,
            "pbkdf2-sha256$1000$" + HEX16,  # below the 600k floor
            "pbkdf2-sha256$599999$" + HEX16,
            "pbkdf2-sha256$6000001$" + HEX16,
            "pbkdf2-sha256$-600000$" + HEX16,
            "pbkdf2-sha256$600_000$" + HEX16,  # Python int() would accept this
            "pbkdf2-sha256$ 600000$" + HEX16,
            "pbkdf2-sha256$600000$",
            "pbkdf2-sha256$600000$" + HEX16[:-2],  # 15 bytes
            "pbkdf2-sha256$600000$" + HEX16 + "0",  # odd hex length
            "pbkdf2-sha256$600000$" + HEX16[:-2] + "zz",
            "pbkdf2-sha256$600000$" + HEX16 + "$00",
            "scrypt$600000$" + HEX16,
            "",
            None,
        ]:
            with self.subTest(salt=salt):
                self.assertFalse(vd.is_passphrase_salt(salt))
                with self.assertRaises(ValueError):
                    vd.derive_key(salt, PASSPHRASE)

    def test_go_bounds_accepted(self):
        for salt, iterations in [
            ("pbkdf2-sha256$600000$" + HEX16, 600000),
            ("pbkdf2-sha256$6000000$" + HEX16, 6000000),
            ("pbkdf2-sha256$+600000$" + HEX16.upper(), 600000),  # strconv.Atoi and hex.DecodeString allow these
            ("pbkdf2-sha256$0600000$" + HEX16 + "ff", 600000),
        ]:
            with self.subTest(salt=salt):
                self.assertEqual(vd.kdf_iterations(salt), iterations)

    def test_cli_refuses_pin_vault(self):
        db = self.dir / "pin.db"
        make_db(db, "00112233445566778899aabbccddeeff")
        r = subprocess.run(
            [sys.executable, "-I", str(SCRIPT), "--db", str(db), "--in", "x.enc", "--out", "x"],
            capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=30,
        )
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("Unsupported vault format", r.stderr)

    def test_round_trip(self):
        try:
            from cryptography.hazmat.primitives.ciphers.aead import AESGCM
        except ImportError:
            self.skipTest("cryptography not installed")
        db = self.dir / "vault.db"
        make_db(db, SALT)
        self.assertEqual(vd.read_salt(str(db)), SALT)
        key = vd.derive_key(SALT, PASSPHRASE)
        nonce = os.urandom(vd.NONCE_SIZE)
        data = nonce + AESGCM(key).encrypt(nonce, b"synthetic image bytes", None)
        self.assertEqual(vd.decrypt_bytes(key, data), b"synthetic image bytes")
        with self.assertRaises(Exception):
            vd.decrypt_bytes(vd.derive_key(SALT, "wrong phrase"), data)


if __name__ == "__main__":
    unittest.main()
