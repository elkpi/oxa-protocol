import unittest

import oxa


class SmokeTest(unittest.TestCase):
    def test_version(self) -> None:
        self.assertEqual(oxa.__version__, "3.5.1")


if __name__ == "__main__":
    unittest.main()
