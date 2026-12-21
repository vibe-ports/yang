# SPDX-License-Identifier: BSD-3-Clause
"""Host controls for daemon cleanup. Run with the pinned dev image available."""
from concurrent.futures import ThreadPoolExecutor
import subprocess
import time
import unittest
import uuid

import cost
import transport


class ContainerCleanup(unittest.TestCase):
    def test_abort(self):
        image = cost.read_artifact(cost.BASE)[0]["image"]
        for reason, timeout, failure in (
                ("timeout", 5, subprocess.TimeoutExpired),
                ("overflow", 15, transport.TransportError)):
            with self.subTest(reason=reason):
                label = "g3-control=" + uuid.uuid4().hex

                def running():
                    return transport.run(["docker", "ps", "-q", "--no-trunc", "--filter",
                                          "label=" + label], text=True, check=True, timeout=5).stdout.split()

                before = running()
                self.assertEqual(before, [])
                script = "exec sleep 45"
                if reason == "overflow":
                    script = "sleep 2; echo overflow; " + script
                args = ["docker", "run", "--rm", "--platform", "linux/amd64",
                        "--label", label, "-e", "TZ=UTC", image, "sh", "-c", script]
                try:
                    with ThreadPoolExecutor(max_workers=1) as pool:
                        job = pool.submit(transport.run, args, timeout=timeout, stdout_limit=1)
                        during = []
                        while not job.done() and not during:
                            time.sleep(0.1)
                            during = running()
                        with self.assertRaises(failure) as raised:
                            job.result()
                        if reason == "overflow":
                            self.assertIn("stdout byte budget", str(raised.exception))
                    after = running()
                    print(reason, "before", before, "during", during, "after", after)
                    self.assertEqual(len(during), 1)
                    self.assertEqual(after, before)
                finally:
                    for container in running():
                        transport.run(["docker", "rm", "-f", container], check=True, timeout=10)


if __name__ == "__main__":
    unittest.main()
