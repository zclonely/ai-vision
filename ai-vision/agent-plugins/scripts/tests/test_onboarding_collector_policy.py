import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import build_plugins
from merge_plugin_dist import merge_index
from verify_plugin_dist import validate_manifest_policy


class PluginUpdatePolicyTests(unittest.TestCase):
    def test_per_version_input_survives_parallel_platform_builds_and_merge(self):
        root = Path(self.enterContext(TemporaryDirectory()))
        source = root / 'codex' / 'cdxhooks'
        policy_dir = source / 'update-policies'
        policy_dir.mkdir(parents=True)
        policy = dict(platform='darwin', arch='arm64', affected_versions=['1.0.0'],
                      collection_modes=['privacy'], level='recommended', reason='Test fixture.')
        (policy_dir / '1.0.1.json').write_text(json.dumps(policy))
        plugin = next(p for p in build_plugins.CATALOG if p['key'] == 'codex')
        self.enterContext(patch.object(build_plugins, 'ROOT', root))
        self.enterContext(patch.object(build_plugins, 'run'))

        def build(version, target, output):
            (source / 'Cargo.toml').write_text(f'[package]\nversion = "{version}"\n')
            binary = source / 'target' / target / 'release/cdxhooks'
            binary.parent.mkdir(parents=True, exist_ok=True)
            binary.write_bytes(b'test collector')
            build_plugins.build(plugin, output, target, False)
            return json.loads((output / 'codex/latest.json').read_text())

        darwin = build('1.0.1', 'aarch64-apple-darwin', root / 'mac')
        linux = build('1.0.1', 'x86_64-unknown-linux-gnu', root / 'linux')
        for first, second in ((darwin, linux), (linux, darwin)):
            merged = merge_index(merge_index(None, first, 'codex'), second, 'codex')
            self.assertEqual(merged['update_policy'], policy)
            validate_manifest_policy(merged, 'codex')
        self.assertNotIn('update_policy', linux)
        self.assertNotIn('update_policy', build('1.0.2', 'aarch64-apple-darwin', root / 'mac'))
        with self.assertRaisesRegex(SystemExit, 'conflicting release update policies'):
            merge_index(darwin.copy(), {**darwin, 'update_policy': {**policy, 'level': 'required'}}, 'codex')
        with self.assertRaisesRegex(ValueError, 'older'):
            validate_manifest_policy({**darwin, 'update_policy': {**policy, 'affected_versions': ['1.0.2']}}, 'codex')
