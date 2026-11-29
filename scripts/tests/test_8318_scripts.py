"""8318 image selection and deployment safeguards with fake Docker and data."""
import copy
from datetime import datetime, timedelta, timezone
import hashlib
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from contextlib import ExitStack, redirect_stdout
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import host_8318_baseline as host
import update_8318_plugin as update
import verify_8318_package as verify


def scheduled_snapshot():
    return {
        'no_pending_work_or_schedulable_rule_in_snapshot': False,
        'quality': {'rules': 1, 'saved_global_scheduling_enabled': True,
                    'explicit_timer_permissions': 1, 'enabled_scheduled_rules_without_hold': 1,
                    'timers_with_persisted_permission': 1, 'pending_schedule_occurrences': 0,
                    'timers_without_next_run': 0,
                    'next_scheduled_run_at': (datetime.now(timezone.utc) + timedelta(minutes=2)).isoformat(),
                    'queued_or_running_model_runs': 0, 'accepted_or_running_rule_commands': 0,
                    'pending_credential_writes': 0, 'preparing_or_verifying_login_holds': 0},
        'account': {'accounts': 0, 'account_relogin_permissions': 0, 'inspection_enabled': False,
                    'global_relogin_enabled': False, 'jobs': 0, 'nonterminal_jobs': 0,
                    'jobs_with_unconfirmed_result': 0, 'accepted_running_or_cancelling_batches': 0,
                    'unconfirmed_conversion_receipts': 0, 'pending_account_commands': 0},
    }


class MaintenanceGuardTests(unittest.TestCase):
    def test_quality_timers_need_explicit_maintenance_flag(self):
        report = scheduled_snapshot()
        original = copy.deepcopy(report)
        with self.assertRaisesRegex(ValueError, 'pending or scheduled work'):
            update.require_idle(report)
        update.require_idle(report, allow_scheduled_maintenance=True)
        self.assertEqual(report, original)

    def test_maintenance_rejects_every_non_timer_risk(self):
        fields = {
            'quality': ('pending_schedule_occurrences', 'queued_or_running_model_runs',
                        'accepted_or_running_rule_commands', 'pending_credential_writes',
                        'preparing_or_verifying_login_holds'),
            'account': ('account_relogin_permissions', 'nonterminal_jobs', 'jobs_with_unconfirmed_result',
                        'accepted_running_or_cancelling_batches', 'unconfirmed_conversion_receipts',
                        'pending_account_commands', 'inspection_enabled', 'global_relogin_enabled'),
        }
        for section, names in fields.items():
            for name in names:
                with self.subTest(section=section, name=name):
                    report = scheduled_snapshot()
                    report[section][name] = True if name.endswith('_enabled') else 1
                    with self.assertRaises(ValueError):
                        update.require_idle(report, allow_scheduled_maintenance=True)

    def test_maintenance_fails_closed_for_missing_or_untyped_counts(self):
        for section, field in (('quality', 'queued_or_running_model_runs'),
                               ('quality', 'enabled_scheduled_rules_without_hold'),
                               ('account', 'pending_account_commands')):
            for value in (None, False, '0', 0.0, -1):
                with self.subTest(section=section, field=field, value=value):
                    report = scheduled_snapshot()
                    report[section][field] = value
                    with self.assertRaises(ValueError):
                        update.require_idle(report, allow_scheduled_maintenance=True)
        with self.assertRaisesRegex(ValueError, 'incomplete maintenance'):
            update.require_idle({'no_pending_work_or_schedulable_rule_in_snapshot': True}, True)

    def test_maintenance_waits_for_a_known_timer_window(self):
        for value in (None, 'not-a-time', '2026-01-01T00:00:00',
                      (datetime.now(timezone.utc) + timedelta(seconds=20)).isoformat()):
            with self.subTest(due=value):
                report = scheduled_snapshot()
                report['quality']['next_scheduled_run_at'] = value
                with self.assertRaises(ValueError):
                    update.require_idle(report, True)
        report = scheduled_snapshot()
        report['quality']['timers_without_next_run'] = 1
        with self.assertRaisesRegex(ValueError, 'known next run'):
            update.require_idle(report, True)


class HostFixture:
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='8318-script-test-')
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.baseline_path = self.directory / 'current-8318-source-baseline.json'
        self.record = {'image': 'ghcr.io/cengyj/cli-proxy-api@sha256:' + 'a' * 64,
                       'image_arch': 'linux/amd64', 'build_version': '8.1.4-codex-fixture',
                       'git_commit': 'c' * 40}
        self.write_baseline(self.record)
        self.baseline = host.load_baseline(self.baseline_path)
        self.image_id = 'sha256:' + 'b' * 64
        self.image = {'Id': self.image_id, 'Os': 'linux', 'Architecture': 'amd64',
                      'RepoDigests': [self.baseline['image']]}
        self.container = {'Id': 'fixture-container', 'Image': self.image_id,
                          'Config': {'Image': 'a-mutable-alias'}, 'State': {'Running': True},
                          'HostConfig': {'PortBindings': {'8317/tcp': [{'HostIp': '127.0.0.1', 'HostPort': '8318'}]}}}
        self.manifest = {'plugin_id': 'credential-ops', 'embedded_login_runtime': True, 'release_build': True,
                         'platform': 'linux', 'arch': 'amd64', 'host_version': self.baseline['host_version'],
                         'host_source': {key: self.baseline[key] for key in
                                         ('source_commit', 'source_baseline', 'baseline_sha256')}}
        self.calls = []
        self.inspector_builds = []
        self.inspector_runs = []

    def write_baseline(self, record):
        self.baseline_path.write_text(json.dumps(record))

    def docker(self, *parts, **kwargs):
        self.calls.append(parts)
        if parts == ('image', 'inspect', self.baseline['image']):
            return json.dumps([self.image]).encode()
        if parts == ('inspect', update.container_name) or parts == ('inspect', self.container['Id']):
            return json.dumps([self.container]).encode()
        self.fail('unexpected Docker command: ' + repr(parts))


class HostBaselineTests(HostFixture, unittest.TestCase):
    def test_baseline_binds_repository_digest_platform_and_source_bytes(self):
        self.assertEqual(self.baseline['image'], self.record['image'])
        self.assertEqual(self.baseline['image_arch'], 'linux/amd64')
        self.assertEqual(self.baseline['baseline_sha256'], hashlib.sha256(self.baseline_path.read_bytes()).hexdigest())
        host.verify_package(self.manifest, self.baseline)

    def test_baseline_rejects_mutable_missing_or_malformed_pins(self):
        for field, value in [('image', None), ('image', 'cpa-local/cliproxyapi:old'),
                             ('image', 'sha256:' + 'a' * 64),
                             ('image', 'ghcr.io/cengyj/cli-proxy-api@sha256:abc'),
                             ('image', ' ghcr.io/cengyj/cli-proxy-api@sha256:' + 'a' * 64),
                             ('image_arch', 'linux/arm64'), ('image_arch', None),
                             ('build_version', ''), ('git_commit', 'unknown')]:
            with self.subTest(field=field, value=value):
                self.write_baseline(dict(self.record, **{field: value}))
                with self.assertRaises(ValueError):
                    host.load_baseline(self.baseline_path)

    def test_package_requires_full_build_and_current_source_provenance(self):
        for field, value in [('plugin_id', None), ('plugin_id', 'model-quality'),
                             ('embedded_login_runtime', False), ('release_build', 1), ('arch', 'arm64'),
                             ('platform', 'darwin'), ('host_version', '8.1.4'), ('host_source', None)]:
            with self.subTest(field=field):
                with self.assertRaises(ValueError):
                    host.verify_package(dict(self.manifest, **{field: value}), self.baseline)
        for field in ('source_commit', 'source_baseline', 'baseline_sha256'):
            with self.subTest(field=field):
                manifest = copy.deepcopy(self.manifest)
                manifest['host_source'][field] = 'stale'
                with self.assertRaisesRegex(ValueError, 'source baseline'):
                    host.verify_package(manifest, self.baseline)

    def test_running_image_id_is_resolved_from_digest_not_config_image_alias(self):
        current, image_id = host.inspect_running_container(self.baseline, update.container_name, self.docker)
        self.assertEqual(current, self.container)
        self.assertEqual(image_id, self.image_id)
        self.assertNotEqual(image_id, self.baseline['image'])
        self.assertEqual(self.calls, [('image', 'inspect', self.baseline['image']),
                                     ('inspect', update.container_name)])

    def test_image_inspection_rejects_wrong_platform_or_digest(self):
        original = self.image
        for field, value in [('Architecture', 'arm64'), ('Os', 'windows'), ('RepoDigests', []),
                             ('RepoDigests', ['ghcr.io/cengyj/cli-proxy-api@sha256:' + 'd' * 64]),
                             ('Id', 'invalid')]:
            with self.subTest(field=field, value=value):
                self.image = dict(original, **{field: value})
                self.calls.clear()
                with self.assertRaises(ValueError):
                    host.inspect_running_container(self.baseline, update.container_name, self.docker)
                self.assertEqual(self.calls, [('image', 'inspect', self.baseline['image'])])

    def test_running_container_rejects_changed_id_even_with_matching_config_image(self):
        self.container['Config']['Image'] = self.baseline['image']
        self.container['Image'] = 'sha256:' + 'd' * 64
        with self.assertRaisesRegex(ValueError, 'image or process changed'):
            host.inspect_running_container(self.baseline, update.container_name, self.docker)
        self.container['Image'] = self.image_id
        self.container['State']['Running'] = False
        with self.assertRaisesRegex(ValueError, 'image or process changed'):
            host.inspect_running_container(self.baseline, update.container_name, self.docker)

    def test_package_smoke_uses_exact_host_platform_and_restores_shared_helpers(self):
        package = self.directory / 'package'
        package.mkdir()
        (package / 'build-manifest.json').write_text(json.dumps(self.manifest))
        output = self.directory / 'smoke.json'
        starts = []

        def docker(*parts, **kwargs):
            if parts[0] == 'run':
                starts.append(parts)
                return b'fixture-container'
            return self.docker(*parts, **kwargs)

        def check(package, output, quality_scope=False, provider_targets=False, cleanup=None):
            self.assertFalse(quality_scope)
            self.assertTrue(provider_targets)
            self.assertTrue(callable(cleanup))
            self.assertEqual(verify.smoke.HOST, self.baseline['image'])
            verify.smoke.docker('run', '-d', '--pull=never', '--network', 'none', verify.smoke.HOST)
            verify.smoke.docker('run', '--rm', '--pull=never', '--network', 'container:fixture', verify.smoke.CURL)
            output.write_text(json.dumps({'image': verify.smoke.HOST}))

        previous_host = verify.smoke.HOST
        with patch.object(verify, 'load_baseline', return_value=self.baseline), \
                patch.object(verify.smoke, 'docker', side_effect=docker) as runner, \
                patch.object(verify.smoke, 'check', side_effect=check):
            previous_connection = verify.smoke.check_backend_connection
            verify.main([str(package), str(output), '--provider-targets'])
            self.assertIs(verify.smoke.docker, runner)
            self.assertIs(verify.smoke.check_backend_connection, previous_connection)
        self.assertEqual(verify.smoke.HOST, previous_host)
        self.assertEqual(starts[0], ('run', '-d', '--platform', 'linux/amd64', '--pull=never',
                                     '--network', 'none', self.baseline['image']))
        self.assertNotIn('--platform', starts[1])
        report = json.loads(output.read_text())
        self.assertNotIn('rule_lifecycle_cleanup', report)
        self.assertEqual(report['image_id'], self.image_id)
        for field, value in self.baseline.items():
            self.assertEqual(report[field], value)

    def test_package_smoke_failure_does_not_leave_global_image_override(self):
        package = self.directory / 'package'
        package.mkdir()
        (package / 'build-manifest.json').write_text(json.dumps(self.manifest))
        previous_host, previous_connection = verify.smoke.HOST, verify.smoke.check_backend_connection
        with patch.object(verify, 'load_baseline', return_value=self.baseline), \
                patch.object(verify.smoke, 'docker', side_effect=self.docker) as runner, \
                patch.object(verify.smoke, 'check', side_effect=RuntimeError('fixture failure')):
            with self.assertRaisesRegex(RuntimeError, 'fixture failure'):
                verify.main([str(package), str(self.directory / 'failed.json')])
            self.assertIs(verify.smoke.docker, runner)
        self.assertEqual(verify.smoke.HOST, previous_host)
        self.assertIs(verify.smoke.check_backend_connection, previous_connection)

    def test_loaded_assets_require_the_recorded_fork_version(self):
        expected = {'index.html': hashlib.sha256(b'fixture UI').hexdigest()}
        version = self.baseline['host_version']

        def get(path, tag=None):
            if path == update.asset_base + 'index.html':
                return (304, {}, b'') if tag else (200, {'ETag': 'fixture-etag'}, b'fixture UI')
            if path == '/management.html':
                return 200, {}, b''
            self.assertEqual(path, '/v0/management/plugins/credential-ops/targets')
            return 401, {'X-CPA-Version': version}, b''

        with patch.object(update, 'get', side_effect=get):
            self.assertEqual(update.verify_loaded(expected, self.baseline['host_version']), expected)
            version = '8.1.4'
            with self.assertRaisesRegex(ValueError, 'unexpected CPA version'):
                update.verify_loaded(expected, self.baseline['host_version'])


class DeploymentTests(HostFixture, unittest.TestCase):
    def setUp(self):
        super().setUp()
        self.data = self.directory / 'data'
        self.data.mkdir()
        (self.data / 'config.yaml').write_text('synthetic configuration')
        (self.data / 'auth').mkdir()
        (self.data / 'auth/fixture.json').write_text('synthetic credential')
        self.plugin = self.data / 'plugins/credential-ops.so'
        self.plugin.parent.mkdir()
        self.plugin.write_bytes(b'old plugin')
        runtime = self.data / update.runtime
        runtime.mkdir(parents=True)
        (runtime / 'fixture-runtime').write_bytes(b'old runtime')
        self.backups = self.directory / 'backups'
        self.backups.mkdir(mode=0o700)
        self.package = self.directory / 'package'
        self.package.mkdir()
        (self.package / 'credential-ops.so').write_bytes(b'new plugin')
        (self.package / 'login-runtime-linux-amd64').mkdir()
        self.manifest.update(checksums={'credential-ops.so': hashlib.sha256(b'new plugin').hexdigest()},
                             ui_source_sha256={'index.html': hashlib.sha256(b'new UI').hexdigest()},
                             plugin_version='0.33.0', ui_version='14.1.0', runtime_version='2.2.1',
                             input_manifest_sha256='e' * 64)
        (self.package / 'build-manifest.json').write_text(json.dumps(self.manifest))
        self.output = self.directory / 'deployment.json'
        self.container['Mounts'] = [{'Destination': '/data', 'Source': str(self.data), 'Type': 'bind', 'RW': True}]
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        for field, value in [('data', self.data), ('backups', self.backups), ('plugin', self.plugin)]:
            self.stack.enter_context(patch.object(update, field, value))
        self.stack.enter_context(patch.object(update, 'load_baseline', return_value=self.baseline))
        self.stack.enter_context(patch.object(update.os, 'umask'))
        self.stack.enter_context(patch.object(update, 'tool', side_effect=self.tool))
        self.stack.enter_context(patch.object(update, 'get', return_value=(200, {'ETag': 'old-etag'}, b'old UI')))
        self.idle = {'no_pending_work_or_schedulable_rule_in_snapshot': True}
        self.snapshot = self.stack.enter_context(patch.object(update, 'snapshot_background', return_value=self.idle))
        self.cold_preflight = self.stack.enter_context(patch.object(update, 'preflight_report', return_value=self.idle))
        self.loaded = self.stack.enter_context(patch.object(update, 'verify_loaded', return_value=self.manifest['ui_source_sha256']))
        self.stack.enter_context(redirect_stdout(io.StringIO()))

    def tool(self, *parts, **kwargs):
        if parts[0] == 'go':
            self.assertEqual(parts[:4], ('go', 'build', '-trimpath', '-o'))
            binary, source = Path(parts[4]), Path(parts[5])
            self.assertEqual(kwargs['cwd'], update.root / 'plugin')
            self.assertTrue(self.container['State']['Running'])
            self.assertTrue(source.is_file())
            binary.write_bytes(source.read_bytes())
            self.inspector_builds.append((binary, source))
            return b''
        if parts[0] != 'docker':
            self.assertEqual(len(self.inspector_builds) % 3, 0)
            self.assertEqual(parts, (str(self.inspector_builds[-3][0]), '--verify-8318-config', str(self.data / 'config.yaml')))
            self.inspector_runs.append(parts)
            return b'{"verified":true}'
        args = parts[1:]
        if args[0] in ('stop', 'start'):
            self.calls.append(args)
            self.assertEqual(args[-1], self.container['Id'])
            self.container['State']['Running'] = args[0] == 'start'
            return b''
        return self.docker(*args, **kwargs)

    def run_update(self, *options):
        update.main([str(self.package), str(self.output), *options])

    def test_approved_scheduled_maintenance_preserves_backup_and_records_permission(self):
        self.snapshot.return_value = scheduled_snapshot()
        self.cold_preflight.return_value = scheduled_snapshot()
        self.run_update('--allow-scheduled-maintenance')
        self.assertEqual(self.plugin.read_bytes(), b'new plugin')
        report = json.loads(self.output.read_text())
        self.assertTrue(report['allow_scheduled_maintenance'])
        self.assertEqual(report['background_preflight'], self.cold_preflight.return_value)
        self.assertEqual((Path(report['private_backup']) / 'plugins/credential-ops.so').read_bytes(), b'old plugin')
        self.assertEqual([p[0] for p in self.calls], ['image', 'inspect', 'stop', 'start'])

    def test_old_plugin_identity_blocks_renaming_before_stop_or_private_reads(self):
        previous = self.data / 'plugins/model-quality.so'
        previous.write_bytes(b'previous plugin identity')
        with self.assertRaisesRegex(ValueError, 'separate verified migration'):
            self.run_update()
        self.assertEqual(previous.read_bytes(), b'previous plugin identity')
        self.assertEqual(self.plugin.read_bytes(), b'old plugin')
        self.assertTrue(self.container['State']['Running'])
        self.assertFalse(any(command[0] in ('stop', 'start') for command in self.calls))
        self.snapshot.assert_not_called()
        self.loaded.assert_not_called()
        self.assertFalse(self.output.exists())

    def test_old_versioned_library_in_native_scan_directory_blocks_update(self):
        previous = self.data / 'plugins/linux/amd64/model-quality-v0.34.8.so'
        previous.parent.mkdir(parents=True)
        previous.write_bytes(b'previous platform plugin')
        with self.assertRaisesRegex(ValueError, 'separate verified migration'):
            self.run_update()
        self.assertEqual(previous.read_bytes(), b'previous platform plugin')
        self.assertEqual(self.plugin.read_bytes(), b'old plugin')
        self.assertFalse(any(command[0] in ('stop', 'start') for command in self.calls))
        self.snapshot.assert_not_called()
        self.loaded.assert_not_called()
        self.assertFalse(self.output.exists())

    def test_symlinked_platform_directory_blocks_update_before_stop(self):
        outside = self.directory / 'outside-platform'
        outside.mkdir()
        previous = outside / 'model-quality-v0.34.8.so'
        previous.write_bytes(b'untouched outside plugin')
        (self.data / 'plugins/linux').mkdir()
        (self.data / 'plugins/linux/amd64').symlink_to(outside, target_is_directory=True)
        with self.assertRaisesRegex(ValueError, 'symbolic link'):
            self.run_update()
        self.assertEqual(previous.read_bytes(), b'untouched outside plugin')
        self.assertEqual(self.plugin.read_bytes(), b'old plugin')
        self.assertFalse(any(command[0] in ('stop', 'start') for command in self.calls))
        self.snapshot.assert_not_called()
        self.assertFalse(self.output.exists())

    def test_old_private_directory_is_preserved_and_never_merged(self):
        previous = self.data / 'plugin-data/model-quality'
        previous.mkdir()
        (previous / 'retained.db').write_bytes(b'untouched private state')
        with self.assertRaisesRegex(ValueError, 'separate verified migration'):
            self.run_update()
        self.assertEqual((previous / 'retained.db').read_bytes(), b'untouched private state')
        self.assertFalse(any(command[0] in ('stop', 'start') for command in self.calls))
        self.snapshot.assert_not_called()

    def test_maintenance_still_rechecks_cold_snapshot_for_pending_work(self):
        self.snapshot.return_value = scheduled_snapshot()
        cold = scheduled_snapshot()
        cold['quality']['pending_schedule_occurrences'] = 1
        self.cold_preflight.return_value = cold
        with self.assertRaisesRegex(ValueError, 'pending_schedule_occurrences'):
            self.run_update('--allow-scheduled-maintenance')
        self.assertEqual(self.plugin.read_bytes(), b'old plugin')
        self.assertTrue(self.container['State']['Running'])
        self.loaded.assert_not_called()
        self.assertFalse(self.output.exists())
        self.assertEqual([p[0] for p in self.calls], ['image', 'inspect', 'stop', 'inspect', 'start'])

    def test_image_mismatch_aborts_before_private_preflight_or_stop(self):
        self.container['Image'] = 'sha256:' + 'd' * 64
        with self.assertRaisesRegex(ValueError, 'image or process changed'):
            self.run_update()
        self.assertEqual(self.calls, [('image', 'inspect', self.baseline['image']),
                                     ('inspect', update.container_name)])
        self.snapshot.assert_not_called()
        self.loaded.assert_not_called()
        self.assertFalse(list(self.backups.iterdir()))

    def test_package_provenance_mismatch_aborts_before_any_docker_read(self):
        self.manifest['host_source']['source_commit'] = 'd' * 40
        (self.package / 'build-manifest.json').write_text(json.dumps(self.manifest))
        with self.assertRaisesRegex(ValueError, 'source baseline'):
            self.run_update()
        self.assertFalse(self.calls)
        self.snapshot.assert_not_called()

    def test_new_pending_work_in_cold_snapshot_aborts_install_and_restarts_old_plugin(self):
        self.cold_preflight.return_value = {'no_pending_work_or_schedulable_rule_in_snapshot': False}
        with self.assertRaisesRegex(ValueError, 'pending or scheduled work'):
            self.run_update()
        self.assertEqual(self.plugin.read_bytes(), b'old plugin')
        self.assertTrue(self.container['State']['Running'])
        self.loaded.assert_not_called()
        self.assertEqual([p[0] for p in self.calls], ['image', 'inspect', 'stop', 'inspect', 'start'])

    def test_idle_preflight_blocks_stop(self):
        self.snapshot.return_value = {'no_pending_work_or_schedulable_rule_in_snapshot': False}
        with self.assertRaisesRegex(ValueError, 'pending or scheduled work'):
            self.run_update()
        self.assertTrue(all(command[0] in ('image', 'inspect') for command in self.calls))
        self.assertEqual(self.plugin.read_bytes(), b'old plugin')
        self.loaded.assert_not_called()

    def test_port_or_mount_change_blocks_stop(self):
        for kind in ('port', 'mount'):
            with self.subTest(kind=kind):
                current = copy.deepcopy(self.container)
                if kind == 'port':
                    current['HostConfig']['PortBindings']['8317/tcp'][0]['HostPort'] = '9999'
                else:
                    current['Mounts'].append({'Destination': '/data/nested'})
                with patch.object(self, 'container', current):
                    with self.assertRaises(ValueError):
                        self.run_update()
                self.assertTrue(all(command[0] in ('image', 'inspect') for command in self.calls))

    def test_cold_backup_and_report_keep_original_volume_and_image_identity(self):
        self.run_update()
        self.assertEqual(self.plugin.read_bytes(), b'new plugin')
        self.snapshot.assert_called_once()
        self.cold_preflight.assert_called_once()
        report = json.loads(self.output.read_text())
        backup = Path(report['private_backup'])
        self.assertEqual((backup / 'plugins/credential-ops.so').read_bytes(), b'old plugin')
        self.assertEqual((backup / 'auth/fixture.json').read_bytes(), b'synthetic credential')
        self.assertEqual((self.data / 'auth/fixture.json').read_bytes(), b'synthetic credential')
        self.assertTrue((backup / 'inventory.json').is_file())
        self.assertEqual(report['image_id'], self.image_id)
        self.assertEqual(report['image'], self.baseline['image'])
        self.assertEqual(report['host_version'], self.baseline['host_version'])
        self.assertEqual(self.loaded.call_args.args[1], self.baseline['host_version'])
        self.assertEqual([p[0] for p in self.calls], ['image', 'inspect', 'stop', 'start'])
        self.assertEqual(len(self.inspector_builds), 3)
        self.assertEqual(len(self.inspector_runs), 1)
        self.assertTrue(all(not binary.exists() for binary, _ in self.inspector_builds))
        evidence = report['inspection_tools']
        for binary, source in self.inspector_builds:
            self.assertEqual(evidence['source_sha256'][source.relative_to(update.root).as_posix()], update.sha(source))
            name = source.stem.removeprefix('inspect_')
            self.assertEqual(evidence['binary_sha256'][name], update.sha(source))

    def test_inspector_build_failure_leaves_running_instance_untouched(self):
        for failed_source in ('inspect_background.go', 'inspect_upgrade_store.go', 'inspect_private_store.go'):
            with self.subTest(source=failed_source):
                self.calls.clear()
                self.inspector_builds.clear()

                def fail_build(*parts, **kwargs):
                    if parts[0] == 'go' and Path(parts[-1]).name == failed_source:
                        raise RuntimeError('inspection build failed')
                    return self.tool(*parts, **kwargs)

                with patch.object(update, 'tool', side_effect=fail_build):
                    with self.assertRaisesRegex(RuntimeError, 'inspection build failed'):
                        self.run_update()
                self.assertTrue(self.container['State']['Running'])
                self.assertEqual(self.plugin.read_bytes(), b'old plugin')
                self.assertTrue(all(call[0] in ('image', 'inspect') for call in self.calls))
                self.snapshot.assert_not_called()
                self.assertFalse(list(self.backups.iterdir()))
                self.assertTrue(all(not binary.exists() for binary, _ in self.inspector_builds))

    def test_failed_load_rolls_back_only_binary_and_retains_cold_backup(self):
        self.loaded.side_effect = [RuntimeError('fixture load failed'), {}]
        with self.assertRaisesRegex(RuntimeError, 'fixture load failed'):
            self.run_update()
        self.assertEqual(self.plugin.read_bytes(), b'old plugin')
        self.assertEqual((self.data / 'auth/fixture.json').read_bytes(), b'synthetic credential')
        self.assertFalse(self.output.exists())
        self.assertEqual(len(list(self.backups.glob('8318-before-*'))), 1)
        self.assertEqual([p[0] for p in self.calls], ['image', 'inspect', 'stop', 'start', 'stop', 'inspect', 'start'])
        self.assertTrue(self.container['State']['Running'])
        self.assertEqual(self.loaded.call_count, 2)
        self.assertEqual(self.loaded.call_args.args[1], self.baseline['host_version'])


if __name__ == '__main__':
    unittest.main()
