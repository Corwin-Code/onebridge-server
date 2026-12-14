import io
import sqlite3
import tempfile
import unittest
from contextlib import closing, redirect_stdout
from pathlib import Path
from unittest.mock import patch

import probe_routes
from fixture_transport import load_fixtures
from native_protocol import ProbeError, check_result
from pilot_ca import chat_fixture, check_chat, native_fixture, reserve


class PilotRehearsal(unittest.TestCase):
    def test_ca_modes_cannot_connect(self):
        for mode, expected in [("--dry-run", 0), ("--offline", 0), ("--live", 2)]:
            with patch.object(probe_routes, "live", side_effect=AssertionError), \
                    patch("socket.socket", side_effect=AssertionError), redirect_stdout(io.StringIO()) as output:
                status = probe_routes.main(["--from", "us-ca", mode])
            self.assertEqual(expected, status)
            if expected == 0:
                self.assertIn('"external_posts": 0', output.getvalue())
                self.assertIn('"planned_posts": 30', output.getvalue())

    def test_restart_does_not_reset_paid_slots(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "fixture.sqlite"
            with closing(sqlite3.connect(path)) as db:
                reserve(db, "id1", "lane1", 4, 4, 2, 8, 10, 1)
            with closing(sqlite3.connect(path)) as db:
                with self.assertRaises(sqlite3.IntegrityError):
                    reserve(db, "id1", "lane1", 4, 4, 2, 8, 10, 1)
                for units, now in ((5, 2), (1, 10)):
                    with self.assertRaises(ProbeError):
                        reserve(db, "id2", "lane1", units, 4, 2, 8, 10, now)
                reserve(db, "id2", "lane1", 4, 4, 2, 8, 10, 2)
                for lane in ("lane1", "lane2"):
                    with self.assertRaises(ProbeError):
                        reserve(db, "id3", lane, 1, 4, 2, 8, 10, 3)

    def test_chat_requires_full_evidence(self):
        _, suites = load_fixtures(probe_routes.HERE / "fixtures")
        suite = suites["responses"]
        native = native_fixture(suite, "responses", "tool")
        check_result(native, "responses", "tool-roundtrip", 1)
        rows = list(chat_fixture("tool", native.model, native))
        invalid = [rows[:-1], rows[:-2] + rows[-1:], rows[1:],
                   [r.replace(b"tool_calls", b"stop") for r in rows],
                   [r.replace(native.call_id.encode(), b"wrong") for r in rows],
                   [r.replace(b'"prompt_tokens": 17', b'"prompt_tokens": 1') for r in rows]]
        for chunks in invalid:
            with self.assertRaises(ProbeError):
                check_chat(chunks, native.model, native, "tool")


if __name__ == "__main__":
    unittest.main()
