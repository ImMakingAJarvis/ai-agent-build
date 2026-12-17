import os, sys, unittest
sys.path.insert(0, os.path.dirname(__file__))
import pcb_bench_check as c

A = '''(kicad_pcb (footprint "R" (property "Reference" "R1") (property "Value" "1k")
 (pad "1" smd (net "A")) (pad "2" smd (net "B")))
 (footprint "C" (property "Reference" "C1") (property "Value" "1u")
 (pad "1" smd (net "B")) (pad "2" smd (net "G"))))'''


class T(unittest.TestCase):
    def cmp(self, a, b, tmp):
        pa, pb = os.path.join(tmp, "a"), os.path.join(tmp, "b")
        open(pa, "w").write(a); open(pb, "w").write(b)
        return c.compare(pa, pb)

    def test_rename_ignored(self, ):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            r = self.cmp(A, A.replace('"R1"', '"R9"').replace('"B"', '"X"'), d)
        self.assertTrue(r["identical"])

    def test_rewire_detected(self):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            r = self.cmp(A, A.replace('(net "G")', '(net "A")'), d)
        self.assertFalse(r["identical"])


if __name__ == "__main__":
    unittest.main()
