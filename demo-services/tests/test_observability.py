import os
import subprocess
import sys
import unittest


class ObservabilityTests(unittest.TestCase):
    def test_disabling_otel_skips_otlp_export_handlers(self):
        environment = os.environ.copy()
        environment["OTEL_ENABLED"] = "false"
        result = subprocess.run(
            [
                sys.executable,
                "-c",
                "import logging; from demo import observability; "
                "assert observability.OTEL_ENABLED is False; "
                "assert not any(isinstance(handler, observability.OTLPHandler) "
                "for handler in logging.getLogger().handlers)",
            ],
            capture_output=True,
            check=False,
            env=environment,
            text=True,
        )

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("otel-collector", result.stderr + result.stdout)


if __name__ == "__main__":
    unittest.main()
