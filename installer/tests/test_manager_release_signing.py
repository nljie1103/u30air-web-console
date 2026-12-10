import base64
import sys
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import deployment  # noqa: E402
import release_signing  # noqa: E402

# RFC 8032 section 7.1, tests 1 and 2.
VECTORS = [
    ("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a", b"",
     "e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b"),
    ("3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c", bytes([0x72]),
     "92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00"),
]


class ReleaseSigningTests(unittest.TestCase):
    def test_rfc8032_vectors(self):
        for public, message, signature in VECTORS:
            pub, sig = bytes.fromhex(public), bytes.fromhex(signature)
            self.assertTrue(release_signing.verify(pub, message, sig))
            self.assertFalse(release_signing.verify(pub, message + b"x", sig))
            self.assertFalse(release_signing.verify(pub, message, sig[:63] + bytes([sig[63] ^ 1])))
        self.assertFalse(release_signing.verify(bytes(32), b"", bytes(64)))
        self.assertFalse(release_signing.verify(b"short", b"", bytes(64)))

    def test_key_file_parsing_matches_device(self):
        key = base64.b64encode(bytes.fromhex(VECTORS[0][0])).decode()
        self.assertEqual(release_signing.parse_keys("# comment\n\n" + key + "\nnot-a-key\n"), [bytes.fromhex(VECTORS[0][0])])
        # The bundled file parses (it may legitimately hold no key yet).
        self.assertIsInstance(release_signing.trusted_keys(), list)

    def test_verify_release(self):
        public, message, signature = VECTORS[1]
        text = base64.b64encode(bytes.fromhex(signature)).decode() + "\n"
        release_signing.verify_release(message, text, [bytes.fromhex(public)])
        with self.assertRaises(ValueError):
            release_signing.verify_release(message, text, [bytes.fromhex(VECTORS[0][0])])
        with self.assertRaises(ValueError):
            release_signing.verify_release(message, "%%%", [bytes.fromhex(public)])

    def test_release_parsing_and_enforcement(self):
        prefix = "https://github.com/" + deployment.REPOSITORY + "/releases/download/v3.1.0/"
        data = {"tag_name": "v3.1.0", "assets": [
            {"name": deployment.PACKAGE_NAME, "browser_download_url": prefix + deployment.PACKAGE_NAME, "digest": "sha256:" + "a" * 64},
            {"name": deployment.PACKAGE_NAME + ".sig", "browser_download_url": prefix + deployment.PACKAGE_NAME + ".sig"},
        ]}
        self.assertEqual(deployment.parse_release(data)["signature_url"], prefix + deployment.PACKAGE_NAME + ".sig")
        data["assets"][1]["browser_download_url"] = "https://evil.example/x.sig"
        with self.assertRaises(ValueError):
            deployment.parse_release(data)
        del data["assets"][1]
        self.assertEqual(deployment.parse_release(data)["signature_url"], "")

    def test_download_requires_signature_when_keys_configured(self):
        import hashlib
        content = b"zip"
        release = {"url": "https://example/zip", "sha256": hashlib.sha256(content).hexdigest(), "signature_url": ""}

        class Response:
            def __init__(self, data):
                self.data = [data, b""]
            def read(self, _n=-1):
                return self.data.pop(0) if self.data else b""
            def __enter__(self):
                return self
            def __exit__(self, *args):
                return False

        with mock.patch.object(deployment, "urlopen", return_value=Response(content)), \
                mock.patch.object(release_signing, "trusted_keys", return_value=[bytes.fromhex(VECTORS[0][0])]):
            with self.assertRaises(ValueError):
                deployment.download_release(release)
        with mock.patch.object(deployment, "urlopen", return_value=Response(content)), \
                mock.patch.object(release_signing, "trusted_keys", return_value=[]):
            self.assertEqual(deployment.download_release(release), content)


if __name__ == "__main__":
    unittest.main()
