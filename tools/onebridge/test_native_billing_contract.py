"""Validate the pay-after-use device contract and the model catalog that lists its prices."""
import json
import unittest
from pathlib import Path

from jsonschema import Draft202012Validator
from openapi_spec_validator import OpenAPIV31SpecValidator

CONTRACTS = Path(__file__).resolve().parents[2] / "contracts/onebridge"
SPEC = json.loads((CONTRACTS / "v1/draft.5/openapi.json").read_text())
OLD = json.loads((CONTRACTS / "v1/draft.4/openapi.json").read_text())
CATALOG = json.loads((CONTRACTS / "model-catalog.openapi.json").read_text())


def validator(spec, name):
    return Draft202012Validator({"components": spec["components"], "$ref": "#/components/schemas/" + name},
                                format_checker=Draft202012Validator.FORMAT_CHECKER)


class NativeBillingContract(unittest.TestCase):
    def test_openapi(self):
        OpenAPIV31SpecValidator(SPEC).validate()
        self.assertEqual((SPEC["openapi"], SPEC["info"]["version"]), ("3.1.1", "0.1.0-draft.5"))
        for name, schema in SPEC["components"]["schemas"].items():
            for example in schema.get("examples", []):
                with self.subTest(name=name):
                    self.assertTrue(validator(SPEC, name).is_valid(example))

    def test_negotiation(self):
        for route in ["profile", "devices"]:
            headers = SPEC["paths"]["/api/v1/client/" + route]["get"]["parameters"]
            header, = (p for p in headers if p.get("name") == "OneBridge-Contract")
            self.assertEqual(header["schema"]["const"], "0.1.0-draft.5")
        profile = SPEC["components"]["schemas"]["Profile"]["properties"]
        self.assertEqual(profile["contract_version"]["enum"], ["0.1.0-draft.5", "0.1.0-draft.2"])

    def test_usage_rules_replace_the_prepaid_ones(self):
        # No request is prepaid any more, on any path.
        self.assertIn("x-prepaid-policy", OLD["info"])
        self.assertNotIn("x-prepaid-policy", SPEC["info"])
        self.assertNotIn("x-usage-policy", OLD["info"])
        route = SPEC["components"]["schemas"]["Route"]
        self.assertNotIn("retail_token_bands", route["properties"])
        self.assertNotIn("RetailTokenBand", SPEC["components"]["schemas"])
        self.assertEqual({e["tool"] for e in route["examples"]}, {"codex_cli", "workbuddy"})
        # A route as the previous version described it without prices is the route of this one.
        for example in route["examples"]:
            self.assertTrue(validator(OLD, "Route").is_valid(example))
        policy = SPEC["info"]["x-usage-policy"]
        self.assertEqual(policy["mode"], "pay_after_use")
        self.assertRegex(policy["minimum_available_units"], r"^[1-9][0-9]*$")
        self.assertEqual((policy["unpaid_account"]["concurrency"], policy["unpaid_account"]["max_output_tokens"]), (2, 16000))
        # Everything outside billing is the contract the previous version had.
        changed = {"/v1/messages", "/v1/responses", "/v1/chat/completions", "/api/v1/client/billing/activity",
                   "/api/v1/admin/onebridge/operations"}
        added = {"/v1/messages/count_tokens", "/v1/responses/compact"}
        self.assertEqual(set(SPEC["paths"]) - set(OLD["paths"]), added)
        for path, item in OLD["paths"].items():
            if path in changed:
                continue
            if path in ("/api/v1/client/profile", "/api/v1/client/devices"):
                continue  # the header constant, checked above
            self.assertEqual(SPEC["paths"][path], item, path)
        # WorkBuddy sends what it did. What changed is how the request is billed and refused.
        chat, before = SPEC["paths"]["/v1/chat/completions"]["post"], OLD["paths"]["/v1/chat/completions"]["post"]
        for part in ["operationId", "security", "requestBody"]:
            self.assertEqual(chat[part], before[part], part)
        self.assertEqual(chat["responses"]["200"], before["responses"]["200"])
        scope = policy["scope"]
        for path in ["/v1/messages", "/v1/responses", "/v1/chat/completions"]:
            self.assertIn(path, scope)

    def test_native_requests(self):
        for path in ["/v1/messages", "/v1/responses", "/v1/responses/compact", "/v1/chat/completions"]:
            responses = SPEC["paths"][path]["post"]["responses"]
            self.assertLessEqual({"200", "402", "403", "422", "429", "503", "default"}, set(responses), path)
            self.assertEqual(responses["403"], {"$ref": "#/components/responses/Reserved"})
            for reason in ["unsupported_feature", "ambiguous_request"]:
                self.assertIn(reason, responses["422"]["description"], path)
            self.assertIn("service_unavailable", responses["503"]["description"], path)
        count = SPEC["paths"]["/v1/messages/count_tokens"]["post"]
        self.assertEqual(count["security"], SPEC["paths"]["/v1/messages"]["post"]["security"])
        self.assertLessEqual({"200", "402", "422"}, set(count["responses"]))
        error = validator(SPEC, "GatewayError")
        self.assertTrue(error.is_valid({"type": "error", "error": {"type": "invalid_request_error", "reason": "unsupported_feature",
                                                                  "message": "tool type web_search_20250305 is not available"}}))
        self.assertTrue(error.is_valid({"type": "error", "error": {"type": "billing_error", "message": "insufficient balance"}}))

    def test_account_summary(self):
        summary = validator(SPEC, "Summary")
        base = dict(available_units="0", arrears_units="54080000", held_units="0", credit_scale=8, credit_currency="CNY",
                    as_of="2026-12-26T04:00:00Z", today_spent_units="354080000", cache_savings_units=None, recent_usage=[])
        self.assertTrue(summary.is_valid(base))
        # Nothing is held any more. The field stays for the clients that read it.
        self.assertIn("held_units", SPEC["components"]["schemas"]["Summary"]["required"])
        # A charge after use: no tariff version, and no tokens while the usage record is missing.
        charged = dict(request_id="client:req-a", tool="claude_code", model="native-claude", state="settled",
                       charged_units="4080000", occurred_at="2026-12-26T03:59:00Z", input_tokens=11000, output_tokens=500,
                       cache_read_tokens=8000, cache_creation_tokens=2000, ttft_ms=420)
        lost = dict(request_id="lost", model="unknown", state="settled", charged_units="1000000", occurred_at="2026-12-26T03:59:30Z")
        self.assertTrue(summary.is_valid({**base, "recent_usage": [charged, lost]}))
        self.assertFalse(summary.is_valid({**base, "arrears_units": "-1"}))
        self.assertFalse(summary.is_valid({**base, "recent_usage": [{**lost, "model": ""}]}))
        # The same answer is valid for a client of the previous version.
        self.assertTrue(validator(OLD, "Summary").is_valid({**base, "recent_usage": [charged, lost]}))
        operations = SPEC["paths"]["/api/v1/admin/onebridge/operations"]["get"]["responses"]["200"]
        data = operations["content"]["application/json"]["schema"]["properties"]["data"]["properties"]
        self.assertLessEqual({"arrears_units", "arrears", "revenue_units"}, set(data))

    def test_daily_reconciliation(self):
        operations = SPEC["paths"]["/api/v1/admin/onebridge/operations"]["get"]["responses"]["200"]
        report = Draft202012Validator(operations["content"]["application/json"]["schema"])
        day = dict(day="2026-12-28", requests=2, charged_units="10000000", cost_units="7500000", extra_requests=2, searches=2,
                   code_runs=3, other_tools=1, side_input_tokens=5000, side_output_tokens=90, regional_requests=1)
        self.assertTrue(report.is_valid({"code": 0, "data": {"reconciliation": [day]}}))
        # A day with a charge that has no usage record has no cost to state.
        self.assertTrue(report.is_valid({"code": 0, "data": {"reconciliation": [{**day, "cost_units": None}]}}))
        self.assertFalse(report.is_valid({"code": 0, "data": {"reconciliation": [{**day, "searches": -1}]}}))
        self.assertFalse(report.is_valid({"code": 0, "data": {"reconciliation": [{"day": "2026-12-28"}]}}))
        # An answer of a gateway that does not report it yet is still valid.
        self.assertTrue(report.is_valid({"code": 0, "data": {"revenue_units": "0"}}))

    def test_model_catalog(self):
        OpenAPIV31SpecValidator(CATALOG).validate()
        self.assertEqual(CATALOG["info"]["version"], "2.1.0")
        page = validator(CATALOG, "PublicCatalog")
        hand = dict(model_id="flat", display_name="Flat", family="Examples", sort_order=1, protocol="chat/completions", tools=["workbuddy"],
                    input_price_cny="1.00", cache_read_price_cny="0.10", output_price_cny="2.00", cache_write_price_cny="0.00")
        writes = {"5m": "0.4125", "1h": "0.66"}
        native = dict(model_id="native", display_name="Native", family="Examples", sort_order=2, protocol="messages", tools=["claude_code"],
                      input_price_cny="0.33", cache_read_price_cny="0.033", output_price_cny="1.65", cache_write_price_cny="0.4125",
                      cache_write_price_cny_by_ttl=writes,
                      price_bands=[
                          dict(max_context_tokens_inclusive=100000, input_price_cny="0.33", cache_read_price_cny="0.033",
                               output_price_cny="1.65", cache_write_price_cny_by_ttl=writes),
                          dict(max_context_tokens_inclusive=None, input_price_cny="1.65", cache_read_price_cny="0.165",
                               output_price_cny="8.25", cache_write_price_cny_by_ttl={"5m": "2.0625", "1h": "3.30"})],
                      time_prices=dict(timezone="Asia/Shanghai", weekdays_only=True,
                                       periods=[dict(start="09:00", end="12:00", price_factor="2"), dict(start="14:00", end="00:00", price_factor="1.5")]))
        wrap = lambda *items: dict(catalog_version=3, currency="CNY", per_tokens=1000000, items=list(items))
        self.assertTrue(page.is_valid(wrap(hand, native)))
        # A Responses model keeps a cache for thirty minutes or twelve hours.
        for kept in [{"30m": "0.50"}, {"30m": "0.50", "12h": "0.80"}, {"5m": "0.50"}]:
            self.assertTrue(page.is_valid(wrap({**native, "cache_write_price_cny_by_ttl": kept})), kept)
        for broken in [
            {**native, "input_price_cny": "0.3300001"},                     # seven decimals
            {**native, "cache_write_price_cny_by_ttl": {"1h": "0.66"}},      # the shortest lifetime is the flat price
            {**native, "cache_write_price_cny_by_ttl": {"12h": "0.66"}},
            {**native, "cache_write_price_cny_by_ttl": {**writes, "30m": "0.50"}},  # the lifetimes of two protocols
            {**native, "cache_write_price_cny_by_ttl": {"30m": "0.50", "1h": "0.66"}},
            {**native, "cache_write_price_cny_by_ttl": {"5m": "0.50", "12h": "0.66"}},
            {**native, "cache_write_price_cny_by_ttl": {**writes, "24h": "0.50"}},
            {**native, "price_bands": native["price_bands"][:1]},           # one band is the flat prices
            {**native, "time_prices": {**native["time_prices"], "periods": []}},
            {**native, "time_prices": {**native["time_prices"], "periods": [dict(start="9:00", end="12:00", price_factor="2")]}},
            {**native, "cost_cny": "0.10"}, {**native, "routes": []}, {**native, "group_id": 901}, {**native, "upstream_model": "x"},
        ]:
            self.assertFalse(page.is_valid(wrap(broken)), broken)
        # What the operator enters is a record with two decimals, not what an account pays.
        edit = CATALOG["components"]["schemas"]["ModelEdit"]
        self.assertNotIn("price_bands", json.dumps(edit))


if __name__ == "__main__":
    unittest.main()
