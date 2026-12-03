"""The draft.3 snapshot must be additive to the released draft.2 contract."""
import json
import unittest

from jsonschema import Draft202012Validator
from openapi_spec_validator import OpenAPIV31SpecValidator
from test_contract import OAS, SPEC, unique_fields

DRAFT = json.loads((OAS.parent / "draft.3" / "openapi.json").read_text(), object_pairs_hook=unique_fields)
NONCE = "a" * 43
REDIRECT = "onebridge://auth/callback"


class DesktopAuthContractTests(unittest.TestCase):
    def accepts(self, name, value):
        root = {"components": DRAFT["components"], "$ref": "#/components/schemas/" + name}
        return Draft202012Validator(root, format_checker=Draft202012Validator.FORMAT_CHECKER).is_valid(value)

    def test_compatible_snapshot(self):
        self.assertEqual((DRAFT["openapi"], DRAFT["info"]["version"]), ("3.1.1", "0.1.0-draft.3"))
        OpenAPIV31SpecValidator(DRAFT).validate()
        for path, operations in SPEC["paths"].items():
            self.assertEqual(DRAFT["paths"][path], operations, path)
        for category, items in SPEC["components"].items():
            for name, item in items.items():
                self.assertEqual(DRAFT["components"][category][name], item, name)
        self.assertEqual(DRAFT["info"]["x-prepaid-policy"], SPEC["info"]["x-prepaid-policy"])

    def test_code_preserves_leading_zero_and_exact_ascii(self):
        body = dict(email="person@example.org", challenge_id=NONCE, code="001234")
        self.assertTrue(self.accepts("EmailCodeVerify", body))
        for value in [1234, "０１２３４５", "12345", "001234\n"]:
            self.assertFalse(self.accepts("EmailCodeVerify", {**body, "code": value}))
        self.assertFalse(self.accepts("EmailCodeSent", dict(challenge_id=NONCE, resend_after_seconds=60, expires_in=300, code="001234")))

    def test_s256_redirect_provider_state_and_verifier(self):
        start = dict(provider="github", redirect_uri=REDIRECT, state=NONCE, code_challenge=NONCE, code_challenge_method="S256")
        self.assertTrue(self.accepts("DesktopOAuthStart", start))
        for key, value in [("provider","other"), ("state",""), ("code_challenge_method","plain"),
                           ("redirect_uri",REDIRECT + "/extra"), ("code_challenge",NONCE + "="), ("code_verifier",NONCE)]:
            self.assertFalse(self.accepts("DesktopOAuthStart", {**start, key:value}), key)
        exchange = dict(provider="google", redirect_uri=REDIRECT, state=NONCE, code=NONCE, code_verifier="~" * 128)
        self.assertTrue(self.accepts("DesktopOAuthExchange", exchange))
        for value in ["x" * 42, "x" * 129, "/" * 43]:
            self.assertFalse(self.accepts("DesktopOAuthExchange", {**exchange, "code_verifier":value}))

    def test_browser_url_and_shared_conditional_second_factor(self):
        path = "/api/v1/client/auth/oauth/authorize?ticket=" + NONCE
        self.assertTrue(self.accepts("DesktopOAuthStarted",dict(authorize_path=path,expires_in=300)))
        for url in ["https://example.org" + path, "//example.org" + path, path + "&token=abc"]:
            self.assertFalse(self.accepts("DesktopOAuthStarted",dict(authorize_path=url,expires_in=300)))
        def data(path):
            return DRAFT["paths"][path]["post"]["responses"]["200"]["content"]["application/json"]["schema"]["properties"]["data"]
        for path in ["email/verify", "oauth/exchange"]:
            self.assertEqual(data("/api/v1/client/auth/" + path), data("/api/v1/auth/login"))
        self.assertEqual(DRAFT["paths"]["/api/v1/client/auth/email/send"]["post"]["security"], [])


if __name__ == "__main__":
    unittest.main()
