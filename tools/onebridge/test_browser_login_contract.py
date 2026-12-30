"""draft.6 adds to the sign-in endpoints of draft.5 and leaves the rest of the contract as it was."""
import json
import unittest
from pathlib import Path

from jsonschema import Draft202012Validator
from openapi_spec_validator import OpenAPIV31SpecValidator

CONTRACTS = Path(__file__).resolve().parents[2] / "contracts/onebridge"
SPEC = json.loads((CONTRACTS / "v1/draft.6/openapi.json").read_text())
OLD = json.loads((CONTRACTS / "v1/draft.5/openapi.json").read_text())
VERSION = "0.1.0-draft.6"
NONCE = "a" * 43
REDIRECT = "onebridge://auth/callback"
AUTH = "/api/v1/client/auth/"
APPROVE = AUTH + "browser/approve"


def accepts(spec, name, value):
    root = {"components": spec["components"], "$ref": "#/components/schemas/" + name}
    return Draft202012Validator(root, format_checker=Draft202012Validator.FORMAT_CHECKER).is_valid(value)


class BrowserLoginContract(unittest.TestCase):
    def test_openapi(self):
        OpenAPIV31SpecValidator(SPEC).validate()
        self.assertEqual((SPEC["openapi"], SPEC["info"]["version"]), ("3.1.1", VERSION))
        for name, schema in SPEC["components"]["schemas"].items():
            for example in schema.get("examples", []):
                with self.subTest(name=name):
                    self.assertTrue(accepts(SPEC, name, example))

    def test_negotiation(self):
        asked = [("profile", "get"), ("devices", "get"), ("auth/methods", "get"), ("auth/oauth/start", "post")]
        for route, method in asked:
            headers = SPEC["paths"]["/api/v1/client/" + route][method]["parameters"]
            header, = (p for p in headers if p.get("name") == "OneBridge-Contract")
            self.assertEqual(header["schema"]["const"], VERSION, route)
        profile = SPEC["components"]["schemas"]["Profile"]["properties"]
        self.assertEqual(profile["contract_version"]["enum"], [VERSION, "0.1.0-draft.2"])

    def test_everything_outside_sign_in_is_the_previous_contract(self):
        self.assertEqual(set(SPEC["paths"]) - set(OLD["paths"]), {APPROVE})
        signing_in = {AUTH + name for name in ["methods", "email/send", "email/verify", "oauth/start", "oauth/authorize", "oauth/exchange"]}
        for path, item in OLD["paths"].items():
            if path in signing_in or path in ("/api/v1/client/profile", "/api/v1/client/devices"):
                continue  # the header constant of the last two is checked above
            self.assertEqual(SPEC["paths"][path], item, path)
        # A device and its wallet read what they read before, apart from the version they are told.
        for route in ["profile", "devices"]:
            now = json.dumps(SPEC["paths"]["/api/v1/client/" + route])
            self.assertEqual(now.replace(VERSION, "0.1.0-draft.5"), json.dumps(OLD["paths"]["/api/v1/client/" + route]))
        changed = {"DesktopAuthMethods", "EmailCodeSend", "DesktopOAuthStart", "DesktopOAuthStarted", "DesktopOAuthExchange", "Profile"}
        schemas, before = SPEC["components"]["schemas"], OLD["components"]["schemas"]
        self.assertEqual(set(schemas) - set(before), {"DesktopLoginApproval", "DesktopLoginApproved"})
        for name, schema in before.items():
            if name not in changed:
                self.assertEqual(schemas[name], schema, name)
        for category, items in OLD["components"].items():
            if category != "schemas":
                self.assertEqual(SPEC["components"][category], items, category)
        self.assertEqual(SPEC["info"]["x-usage-policy"], OLD["info"]["x-usage-policy"])
        self.assertEqual(SPEC["security"], OLD["security"])

    def test_what_a_released_client_sends_is_still_accepted(self):
        start = dict(provider="github", redirect_uri=REDIRECT, state=NONCE, code_challenge=NONCE, code_challenge_method="S256")
        exchange = dict(provider="google", redirect_uri=REDIRECT, state=NONCE, code=NONCE, code_verifier="~" * 128)
        bodies = [("EmailCodeSend", dict(email="person@example.org")), ("DesktopOAuthStart", start), ("DesktopOAuthExchange", exchange),
                  ("EmailCodeVerify", dict(email="person@example.org", challenge_id=NONCE, code="001234"))]
        for name, body in bodies:
            self.assertTrue(accepts(OLD, name, body), name)
            self.assertTrue(accepts(SPEC, name, body), name)
        # What it is answered is the answer of its own version, which this one does not describe.
        old = dict(auth_contract_version="0.1.0-draft.3", email_code=False, password=True, oauth_providers=[])
        self.assertTrue(accepts(OLD, "DesktopAuthMethods", old))
        self.assertFalse(accepts(SPEC, "DesktopAuthMethods", old))
        self.assertIn("draft.3", SPEC["paths"][AUTH + "methods"]["get"]["parameters"][0]["description"])

    def test_methods_say_what_is_left_under_human_verification(self):
        base = dict(auth_contract_version=VERSION, email_code=False, verified_email_code=True, browser_login=True, password=False, oauth_providers=[])
        self.assertTrue(accepts(SPEC, "DesktopAuthMethods", base))
        self.assertTrue(accepts(SPEC, "DesktopAuthMethods", {**base, "invitation_required_for_registration": True}))
        for missing in ["verified_email_code", "browser_login", "password", "email_code", "oauth_providers"]:
            self.assertFalse(accepts(SPEC, "DesktopAuthMethods", {k: v for k, v in base.items() if k != missing}), missing)
        self.assertFalse(accepts(SPEC, "DesktopAuthMethods", {**base, "oauth_providers": ["browser"]}))
        self.assertFalse(accepts(SPEC, "DesktopAuthMethods", {**base, "captcha": "turnstile"}))
        # The previous version could not say that a password needs the verification too.
        self.assertEqual(OLD["components"]["schemas"]["DesktopAuthMethods"]["properties"]["password"].get("const"), True)

    def test_a_code_is_mailed_to_a_request_that_proves_a_person_is_asking(self):
        body = dict(email="person@example.org")
        self.assertTrue(accepts(SPEC, "EmailCodeSend", {**body, "turnstile_token": "proof"}))
        self.assertTrue(accepts(SPEC, "EmailCodeSend", {**body, "tencent_captcha_ticket": "ticket", "tencent_captcha_randstr": "@rand"}))
        for extra in [{"turnstile_token": ""}, {"turnstile_token": 1}, {"captcha": "proof"}, {"tencent_captcha_ticket": ""}]:
            self.assertFalse(accepts(SPEC, "EmailCodeSend", {**body, **extra}), extra)
            self.assertFalse(accepts(OLD, "EmailCodeSend", {**body, **extra}), extra)
        send = SPEC["paths"][AUTH + "email/send"]["post"]
        self.assertEqual(send["security"], [])
        for reason in ["browser_verification_required", "verification_failed"]:
            self.assertIn(reason, send["responses"]["403"]["description"])
        self.assertNotIn("403", OLD["paths"][AUTH + "email/send"]["post"]["responses"])

    def test_a_desktop_signs_in_through_the_browser(self):
        start = dict(provider="browser", redirect_uri=REDIRECT, state=NONCE, code_challenge=NONCE, code_challenge_method="S256")
        self.assertTrue(accepts(SPEC, "DesktopOAuthStart", start))
        self.assertFalse(accepts(OLD, "DesktopOAuthStart", start))
        self.assertFalse(accepts(SPEC, "DesktopOAuthStart", {**start, "provider": "wechat"}))
        self.assertFalse(accepts(SPEC, "DesktopOAuthStart", {**start, "code_challenge_method": "plain"}))
        exchange = dict(provider="browser", redirect_uri=REDIRECT, state=NONCE, code=NONCE, code_verifier="~" * 43)
        self.assertTrue(accepts(SPEC, "DesktopOAuthExchange", exchange))
        self.assertFalse(accepts(SPEC, "DesktopOAuthExchange", {**exchange, "code_verifier": "x" * 42}))
        # How long the ticket can be opened is not how long the sign-in may take.
        path = AUTH + "oauth/authorize?ticket=" + NONCE
        self.assertTrue(accepts(SPEC, "DesktopOAuthStarted", dict(authorize_path=path, expires_in=300, completes_in=960)))
        self.assertFalse(accepts(SPEC, "DesktopOAuthStarted", dict(authorize_path=path, expires_in=300)))
        self.assertFalse(accepts(SPEC, "DesktopOAuthStarted", dict(authorize_path="https://example.org" + path, expires_in=300, completes_in=960)))
        # The ticket leads to the provider, or to the page of this site that asks for the approval.
        location = SPEC["paths"][AUTH + "oauth/authorize"]["get"]["responses"]["302"]["headers"]["Location"]["schema"]
        goes = Draft202012Validator(location, format_checker=Draft202012Validator.FORMAT_CHECKER).is_valid
        self.assertTrue(goes("https://github.com/login/oauth/authorize?state=x"))
        self.assertTrue(goes("/auth/desktop?request=" + NONCE))
        for elsewhere in ["//example.org/auth/desktop?request=" + NONCE, "/auth/desktop?request=short", "http://example.org/",
                          "/auth/desktop?request=" + NONCE + "&next=https://example.org", "/dashboard"]:
            self.assertFalse(goes(elsewhere), elsewhere)

        def data(path):
            return SPEC["paths"][path]["post"]["responses"]["200"]["content"]["application/json"]["schema"]["properties"]["data"]
        self.assertEqual(data(AUTH + "oauth/exchange"), data("/api/v1/auth/login"))

    def test_the_signed_in_account_approves(self):
        approve = SPEC["paths"][APPROVE]["post"]
        self.assertEqual(approve["security"], [{"UserSession": []}])
        self.assertTrue(accepts(SPEC, "DesktopLoginApproval", dict(request=NONCE, allow=False)))
        for body in [dict(request=NONCE), dict(allow=True), dict(request=NONCE, allow="yes"), dict(request="short", allow=True),
                     dict(request=NONCE, allow=True, account=7)]:
            self.assertFalse(accepts(SPEC, "DesktopLoginApproval", body), body)
        allowed = REDIRECT + "?code=" + NONCE + "&state=" + NONCE
        self.assertTrue(accepts(SPEC, "DesktopLoginApproved", dict(callback_url=allowed)))
        self.assertTrue(accepts(SPEC, "DesktopLoginApproved", dict(callback_url=REDIRECT + "?error=access_denied&state=" + NONCE)))
        for elsewhere in ["https://example.org/?next=" + allowed, REDIRECT, "onebridge://other/callback?code=" + NONCE, " " + allowed]:
            self.assertFalse(accepts(SPEC, "DesktopLoginApproved", dict(callback_url=elsewhere)), elsewhere)
        self.assertLessEqual({"200", "400", "401", "403", "410", "429", "default"}, set(approve["responses"]))
        self.assertIn("approval_browser_mismatch", approve["responses"]["403"]["description"])
        self.assertIn("request_expired", approve["responses"]["410"]["description"])


if __name__ == "__main__":
    unittest.main()
