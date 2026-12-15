import os
from pathlib import Path
import sys
import tempfile
import unittest
import zipfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import build_official_plugin as builder


class PluginArchiveTests(unittest.TestCase):
    def test_single_library_is_independent_of_path_time_and_permissions(self):
        for suffix in ('so', 'dylib'):
            with self.subTest(suffix=suffix), tempfile.TemporaryDirectory() as tmp:
                payload = bytes(range(256)) * 4097
                outputs = []
                for name, when, mode in [('first', 946684800, 0o600), ('second', 1700000000, 0o755)]:
                    root = Path(tmp) / name
                    root.mkdir()
                    library = root / ('credential-ops.' + suffix)
                    library.write_bytes(payload)
                    library.chmod(mode)
                    os.utime(library, (when, when))
                    archive = root / 'fixture.zip'
                    builder.write_plugin_archive(archive, library)
                    with zipfile.ZipFile(archive) as package:
                        self.assertEqual(package.namelist(), [library.name])
                        member = package.infolist()[0]
                        self.assertEqual(member.date_time, (1980, 1, 1, 0, 0, 0))
                        self.assertEqual(member.external_attr >> 16, 0o100644)
                        self.assertEqual(member.compress_type, zipfile.ZIP_DEFLATED)
                        self.assertEqual(package.read(library.name), payload)
                    outputs.append(archive.read_bytes())
                self.assertEqual(outputs[0], outputs[1])

    def test_changed_library_replaces_the_archive_and_changes_its_digest(self):
        with tempfile.TemporaryDirectory() as tmp:
            library = Path(tmp) / 'credential-ops.so'
            archive = Path(tmp) / 'fixture.zip'
            library.write_bytes(b'first')
            builder.write_plugin_archive(archive, library)
            previous = builder.digest(archive)
            library.write_bytes(b'second')
            builder.write_plugin_archive(archive, library)
            self.assertNotEqual(builder.digest(archive), previous)
            with zipfile.ZipFile(archive) as package:
                self.assertEqual(package.namelist(), [library.name])
                self.assertEqual(package.read(library.name), b'second')
