"""Keep the management sidebar mark self-contained in both native editions."""
import json
from pathlib import Path
import re
import unittest
import xml.etree.ElementTree as ET


UI = Path(__file__).resolve().parents[2] / 'plugin/ui'


class SidebarLogoTests(unittest.TestCase):
    def test_only_the_sidebar_logo_is_published_as_svg(self):
        files = json.loads((UI / 'public_assets.json').read_text())
        self.assertEqual([name for name in files if name.endswith('.svg')], ['logo.svg'])
        for edition in ('embed.go', 'embed_host_oauth.go'):
            assets = re.search(r'^//go:embed (.*)$', (UI / edition).read_text(), re.M)[1].split()
            self.assertEqual(assets.count('logo.svg'), 1)

    def test_static_vector_has_only_local_paint_references(self):
        body = (UI / 'logo.svg').read_bytes()
        self.assertNotIn(b'<!', body)
        self.assertNotIn(b'<?', body)
        root = ET.fromstring(body)
        self.assertEqual(root.tag, '{http://www.w3.org/2000/svg}svg')
        _, _, width, height = map(float, root.attrib['viewBox'].split())
        self.assertEqual(width, height)
        self.assertGreater(width, 0)
        paint = set()
        refs = set()
        for node in root.iter():
            self.assertIn(node.tag.rsplit('}', 1)[-1], {
                'svg', 'defs', 'linearGradient', 'radialGradient', 'stop', 'path', 'g', 'circle', 'rect'
            })
            for key, value in node.attrib.items():
                self.assertNotIn('href', key.lower())
                self.assertFalse(key.lower().startswith('on') or key == 'style')
                if key == 'id':
                    self.assertNotIn(value, paint)
                    paint.add(value)
                if 'url(' in value.lower():
                    self.assertRegex(value, r'^url\(#[a-zA-Z0-9_-]+\)$')
                    refs.add(value[5:-1])
        self.assertTrue(refs <= paint)
