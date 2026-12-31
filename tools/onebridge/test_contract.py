"""Run with openapi-spec-validator 0.7.2. The probe itself uses only the standard library."""

import hashlib
import json
import unittest
from collections import Counter
from decimal import Decimal

from jsonschema import Draft202012Validator
from openapi_spec_validator import OpenAPIV31SpecValidator

from fixture_transport import load_fixtures
from native_protocol import CASES, check_result, parse_reply, request_body
from probe_routes import HERE, OAS, SPEC_SHA


def unique_fields(pairs):
    keys = Counter(key for key, _ in pairs)
    if any(n > 1 for n in keys.values()):
        raise ValueError("duplicate JSON property")
    return dict(pairs)


SPEC = json.loads(OAS.read_text(), object_pairs_hook=unique_fields)
SCHEMAS = SPEC["components"]["schemas"]


class ContractTests(unittest.TestCase):
    def accepts(self, name, obj, valid=True):
        validator = Draft202012Validator({"components": SPEC["components"], "$ref": "#/components/schemas/" + name},
                                         format_checker=Draft202012Validator.FORMAT_CHECKER)
        self.assertEqual(validator.is_valid(obj), valid, name)

    def test_model_catalog_contract(self):
        spec = json.loads((OAS.parents[1] / "model-catalog.openapi.json").read_text(), object_pairs_hook=unique_fields)
        OpenAPIV31SpecValidator(spec).validate()
        public = spec["paths"]["/api/v1/public/models"]["get"]
        self.assertEqual(public["security"], [])
        stream = spec["paths"]["/api/v1/public/models/events"]["get"]
        self.assertEqual(stream["security"], [])
        self.assertIn("text/event-stream", stream["responses"]["200"]["content"])
        for status in ("200", "304"):
            headers = public["responses"][status]["headers"]
            self.assertEqual(headers["Cache-Control"]["schema"]["const"], "no-cache")
            self.assertTrue(headers["ETag"]["required"])
        self.assertNotIn("content", public["responses"]["304"])
        operation = spec["paths"]["/api/admin/models/publish"]["post"]
        self.assertEqual(operation.get("security", spec["security"]), [{"OperatorSession": []}])
        # WorkBuddy models are published one at a time, like any other.
        self.assertNotIn("/api/admin/models/workbuddy", spec["paths"])
        self.assertNotIn("WorkBuddyPublication", spec["components"]["schemas"])
        validator = Draft202012Validator({"components": spec["components"], "$ref": "#/components/schemas/PublicCatalog"})
        model = dict(model_id="demo", display_name="Demo", family="Examples", sort_order=1,
                     protocol="responses", tools=["codex_cli"], input_price_cny="1.00",
                     cache_read_price_cny="0.10", output_price_cny="2.00", cache_write_price_cny="0.00")
        page = dict(catalog_version=1, currency="CNY", per_tokens=1000000, items=[model])
        validator.validate(page)
        validator.validate({**page, "items": []})
        for field in ("routes", "cost_cny", "upstream_model", "account_id", "group_id"):
            self.assertFalse(validator.is_valid({**page, "items": [{**model, field: "private"}]}))
        # An operator states every price. Zero is a price; a missing one is not.
        edit = Draft202012Validator({"components": spec["components"], "$ref": "#/components/schemas/ModelEdit"})
        body = dict(expected_version=1, display_name="Demo", family="Examples", tools=["claude_code"],
                    input_price_cny="1.00", cache_read_price_cny="0.10", output_price_cny="2.00", cache_write_price_cny="0")
        edit.validate(body)
        for price in ("input_price_cny", "cache_read_price_cny", "output_price_cny", "cache_write_price_cny"):
            self.assertFalse(edit.is_valid({k: v for k, v in body.items() if k != price}), price)

    def test_account_sync_contract(self):
        spec = json.loads((OAS.parents[1] / "account-sync.openapi.json").read_text(), object_pairs_hook=unique_fields)
        OpenAPIV31SpecValidator(spec).validate()
        self.assertEqual(spec["security"], [{"UserSession": []}])
        health = spec["paths"]["/health"]["get"]
        self.assertEqual(health["security"], [])
        self.assertEqual(health["responses"]["200"]["headers"]["Cache-Control"]["schema"]["const"], "no-store")
        self.assertEqual(spec["paths"]["/api/v1/public/desktop-version"]["get"]["security"], [])
        version = spec["components"]["schemas"]["DesktopVersion"]["properties"]["latest_version"]
        self.assertEqual(version["examples"], ["1.0.0"])
        patch = Draft202012Validator(spec["components"]["schemas"]["ProfilePatch"])
        patch.validate({"nickname": "OneBridge", "avatar": None})
        for invalid in ({}, {"avatar": "data:image/svg+xml;base64,PHN2Zz4="}, {"avatar": "https://example.invalid"},
                        {"nickname": "A", "user_id": 42}):
            self.assertFalse(patch.is_valid(invalid))
        for path in ("/api/v1/user/profile", "/api/v1/client/account/profile"):
            op = spec["paths"][path]["patch"]
            self.assertIn("204", op["responses"])
            self.assertNotIn("security", op)
        inbox = spec["paths"]["/api/v1/client/notifications"]
        self.assertEqual(set(inbox), {"get", "delete"})

    def test_commercial_console_contract(self):
        spec = json.loads((OAS.parents[1] / "console-operations.openapi.json").read_text(), object_pairs_hook=unique_fields)
        OpenAPIV31SpecValidator(spec).validate()
        schema = {"components": spec["components"], "$ref": "#/components/schemas/Batch"}
        validator = Draft202012Validator(schema)
        self.assertTrue(validator.is_valid({"kind": "redemption", "count": 2, "face_fen": 2000}))
        self.assertTrue(validator.is_valid({"kind": "coupon", "count": 1, "discount_bps": 2500}))
        self.assertFalse(validator.is_valid({"kind": "coupon", "count": 1, "discount_bps": 10000}))
        self.assertFalse(validator.is_valid({"kind": "redemption", "count": 1, "face_fen": 2000, "discount_bps": 10}))
        bonus = Draft202012Validator({"components": spec["components"], "$ref": "#/components/schemas/TopupBonusSave"})
        change = {"amount_cny_fen": "10000", "bonus_bps": 1000, "expected_bonus_units": "0"}
        self.assertTrue(bonus.is_valid({"offers": [change]}))
        self.assertFalse(bonus.is_valid({"offers": []}))
        self.assertFalse(bonus.is_valid({"offers": [{**change, "bonus_bps": 5001}]}))
        self.assertFalse(bonus.is_valid({"offers": [{**change, "grant_units": "1"}]}))
        self.assertEqual(set(spec["paths"]["/api/admin/commerce/topup-offers"]), {"get", "put"})
        gift = Draft202012Validator({"components": spec["components"], "$ref": "#/components/schemas/SignupGiftSave"})
        switch = {"enabled": True, "daily_budget_units": None, "expected_enabled": False, "expected_daily_budget_units": None}
        self.assertTrue(gift.is_valid(switch))
        self.assertTrue(gift.is_valid({**switch, "daily_budget_units": "5000000000"}))
        self.assertFalse(gift.is_valid({**switch, "daily_budget_units": 5000000000}))
        self.assertFalse(gift.is_valid({**switch, "grant_units": "300000000"}))
        self.assertFalse(gift.is_valid({k: v for k, v in switch.items() if k != "expected_enabled"}))
        shown = Draft202012Validator({"components": spec["components"], "$ref": "#/components/schemas/SignupGift"})
        nothing = {"accounts": 0, "units": "0"}
        off = {"enabled": False, "grant_units": "500000000", "daily_budget_units": None, "since": None,
               "granted_today": nothing, "granted_total": nothing}
        self.assertTrue(shown.is_valid({"gift": off, "max_daily_budget_units": "10000000000000"}))
        self.assertTrue(shown.is_valid({"gift": {**off, "enabled": True, "daily_budget_units": "5000000000", "since": "2026-12-31T08:00:00Z"},
                                        "max_daily_budget_units": "10000000000000"}))
        self.assertFalse(shown.is_valid({"gift": {**off, "granted_today": {"accounts": 1}}, "max_daily_budget_units": "10000000000000"}))
        self.assertEqual(set(spec["paths"]["/api/admin/commerce/signup-gift"]), {"get", "put"})
        self.assertEqual(spec["security"], [{"UserSession": []}])

    def test_pinned_311_and_all_schema_examples(self):
        self.assertEqual(hashlib.sha256(OAS.read_bytes()).hexdigest(), SPEC_SHA)
        self.assertEqual((SPEC["openapi"], SPEC["info"]["version"]), ("3.1.1", "0.1.0-draft.2"))
        OpenAPIV31SpecValidator(SPEC).validate()
        for name, schema in SCHEMAS.items():
            for example in schema.get("examples", []):
                with self.subTest(name=name):
                    self.accepts(name, example)

    def test_actual_probe_bodies_and_native_fixtures(self):
        _, suites = load_fixtures(HERE / "fixtures")
        for protocol, suite in suites.items():
            request_schema, record = (("MessagesRequest", "Message") if protocol == "messages"
                                      else ("ResponsesRequest", "ResponseRecord"))
            for case in CASES:
                self.accepts(request_schema, request_body(protocol, suite["model"], case))
            self.accepts(record, suite["replies"]["text"]["json"])
            tool = suite["replies"]["tool"]["events"]
            packets = (b"data: " + json.dumps(event).encode() + b"\n\n" for event in tool)
            previous = parse_reply(protocol, suite["model"], True, packets, lambda _: None)
            check_result(previous, protocol, "tool-roundtrip", 1)
            self.accepts(request_schema, request_body(protocol, suite["model"], "tool-roundtrip", previous))

    def test_recovery_and_ping_permissions(self):
        binding = SCHEMAS["DeviceBind"]["examples"][0]
        self.accepts("DeviceBind", binding)
        self.accepts("DeviceBind", {**binding, "rotate": True}, False)
        self.accepts("DeviceBind", {**binding, "rotate": True, "expected_binding_id": "old"})
        self.accepts("DeviceBind", {**binding, "expected_binding_id": "old"}, False)
        conflict = {"code": 409, "reason": "binding_exists", "message": "fixture"}
        self.accepts("BindConflict", conflict, False)
        self.accepts("BindConflict", {**conflict, "metadata": {"binding_id": "old"}})
        row = {**binding, "binding_id": "b", "status": "active"}
        self.accepts("DeviceBindingPage", {"items": [row]})
        self.accepts("DeviceBindingPage", {"items": [{**row, "device_api_key": "fixture"}]}, False)
        ping = SPEC["paths"]["/api/v1/client/diagnostics/ping"]["post"]
        self.assertEqual(ping["security"], [{"UserSession": []}])
        self.assertTrue({"401", "403", "404"} <= ping["responses"].keys())
        self.accepts("DeviceCheck", {"binding_id": "b", "method": "binding_lookup", "state": "expired"})
        self.accepts("DeviceCheck", {"binding_id": "b", "method": "presented_key", "state": "expired"}, False)

    def test_legacy_shapes_nulls_and_cny_integer_units(self):
        summary = SCHEMAS["Summary"]["examples"][0]
        legacy = {k: summary[k] for k in SCHEMAS["Summary"]["required"]}
        legacy_row = {k: summary["recent_usage"][0][k] for k in SCHEMAS["UsageItem"]["required"]}
        self.accepts("Summary", {**legacy, "recent_usage": [legacy_row]})
        self.accepts("Summary", {**legacy, "credit_currency": "USD"}, False)
        for field in ("today_spent_units", "cache_savings_units"):
            for amount, valid in ((None, True), ("0", True), (0, False), ("-1", False)):
                self.accepts("Summary", {**legacy, field: amount}, valid)
        for field in ("input_tokens", "output_tokens", "cache_read_tokens", "cache_creation_tokens", "ttft_ms"):
            for value, valid in ((None, True), (0, True), (-1, False)):
                self.accepts("UsageItem", {**legacy_row, field: value}, valid)
        route = SCHEMAS["Route"]["examples"][0]["retail_token_bands"][0]
        rate = Decimal(route["output_units_per_million"]) / 100_000_000 / 1_000_000
        self.assertEqual((rate * 2048, rate * 4096), (Decimal(".0663552"), Decimal(".1327104")))
        policy = SPEC["info"]["x-prepaid-policy"]
        low = policy["trial_or_low_balance"]
        self.assertEqual((policy["epsilon_units"], low["preferred_cli_output_tokens"],
                          low["fallback_cli_output_tokens"], low["account_concurrency"]), ("0", 4096, 2048, 1))
        for path in ("/v1/messages", "/v1/responses"):
            self.assertTrue({"402", "422", "429", "503"} <= SPEC["paths"][path]["post"]["responses"].keys())


if __name__ == "__main__":
    unittest.main()
