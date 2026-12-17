"""Validate the opt-in WorkBuddy contract and the protected administrator route."""
import json
import unittest
from pathlib import Path
from openapi_spec_validator import OpenAPIV31SpecValidator

ROOT = Path(__file__).resolve().parents[2] / "contracts/onebridge/v1"
SPEC = json.loads((ROOT / "draft.4/openapi.json").read_text())
OLD = json.loads((ROOT / "draft.3/openapi.json").read_text())

class WorkBuddyContract(unittest.TestCase):
    def test_openapi(self):
        OpenAPIV31SpecValidator(SPEC).validate()
        self.assertEqual(SPEC["info"]["version"], "0.1.0-draft.4")
        self.assertEqual(SPEC["openapi"], "3.1.1")

    def test_native_routes_and_legacy_rates(self):
        for route in ["/v1/messages", "/v1/responses", "/api/v1/client/diagnostics/ping"]:
            self.assertEqual(SPEC["paths"][route], OLD["paths"][route])
        self.assertEqual(SPEC["info"]["x-prepaid-policy"], OLD["info"]["x-prepaid-policy"])
        self.assertEqual(SPEC["paths"]["/v1/chat/completions"]["post"]["security"], [{"DeviceBearer": []}])
        for route in ["profile", "devices"]:
            headers = SPEC["paths"]["/api/v1/client/"+route]["get"]["parameters"]
            header, = (p for p in headers if p.get("name") == "OneBridge-Contract")
            self.assertEqual(header["schema"]["const"], SPEC["info"]["version"])
        profile = SPEC["components"]["schemas"]["Profile"]["properties"]
        self.assertEqual(profile["contract_version"]["enum"],
                         [SPEC["info"]["version"], "0.1.0-draft.2"])
        self.assertEqual(profile["credit_scale"]["const"], 8)
        self.assertEqual(SPEC["components"]["schemas"]["Tool"]["enum"], ["claude_code","codex_cli","workbuddy"])

if __name__ == "__main__":
    unittest.main()
