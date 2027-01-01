# SPDX-License-Identifier: GPL-3.0-only
import io
from pathlib import Path
import runpy
import struct
import tempfile
import unittest

embed = runpy.run_path(str(Path(__file__).with_name("rehearse-bios.py")))["embed"]


class TestFixtureBootCode(unittest.TestCase):
	def test_embed_preserves_partition_map_and_checks_space(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			boot = bytearray(512)
			boot[510:] = bytes((85, 170))
			struct.pack_into("<Q", boot, 92, 1)
			(d / "boot.img").write_bytes(boot)
			core = bytearray(1500)
			struct.pack_into("<Q", core, 500, 2)
			(d / "core").write_bytes(core)
			original = b"M" * (2052 * 512)
			f = io.BytesIO(original)
			for first, end in [(0, 2048), (2048, 2050)]:
				with self.assertRaises(ValueError):
					embed(f, d, d / "core", first, end)
				self.assertEqual(f.getvalue(), original)
			embed(f, d, d / "core", 2048, 2051)
			data = f.getvalue()
			self.assertEqual(data[440:2048*512], original[440:2048*512])
			self.assertEqual(data[2051*512:], original[2051*512:])
			self.assertEqual(struct.unpack_from("<Q", data, 92), (2048,))
			self.assertEqual(struct.unpack_from("<QHH", data, 2048*512+500), (2049, 2, 0x820))
