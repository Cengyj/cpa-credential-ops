"""Load the full amd64 package in a disposable copy of the 8318 host image.

Uses only synthetic credentials and a network-isolated scratch volume. The live
8318 instance and its data are never mounted into this verification container.
"""
import argparse
import json
import time
from pathlib import Path

import smoke_ui_package as smoke
from host_8318_baseline import inspect_image, load_baseline, verify_package


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('package', type=Path)
    parser.add_argument('output', type=Path)
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument('--provider-targets', action='store_true')
    modes.add_argument('--quality-scope', action='store_true')
    modes.add_argument('--provider-route', action='store_true')
    args = parser.parse_args(argv)
    baseline = load_baseline()
    manifest = json.loads((args.package / 'build-manifest.json').read_text())
    verify_package(manifest, baseline)
    image_id = inspect_image(baseline, smoke.docker)
    previous_host = smoke.HOST
    smoke.HOST = baseline['image']
    invoke = smoke.docker

    def docker(*parts, **kwargs):
        if parts[:2] == ('run', '-d') and smoke.HOST in parts:
            parts = (*parts[:2], '--platform', baseline['image_arch'], *parts[2:])
        return invoke(*parts, **kwargs)

    smoke.docker = docker
    connection_check = smoke.check_backend_connection
    task_checks = []
    lifecycle = {}

    def verify_rule_cleanup(phase, get, fetch, prefix):
        command_path = prefix + '/rules/commands?idempotency_key='
        create = {'name': 'isolated-lifecycle', 'target_scope': 'all_enabled',
                  'models': ['isolated-no-upstream'], 'question_id': 'logic-boxes',
                  'enabled': True, 'idempotency_key': 'lifecycle-create'}

        def wait_command(key):
            until = time.monotonic() + 15
            while time.monotonic() < until:
                result = fetch(command_path + key)
                if result['state'] not in ('accepted', 'running'):
                    return result
                time.sleep(.1)
            raise AssertionError('isolated lifecycle command did not finish')

        if phase == 'load':
            status, raw = get(prefix + '/rules', True, create)
            assert status == 200
            rule = json.loads(raw)
            lifecycle['id'] = rule['id']
            lifecycle['run_input'] = {'id': rule['id'], 'revision': rule['revision'], 'idempotency_key': 'lifecycle-run'}
            status, _ = get(prefix + '/rules/run', True, lifecycle['run_input'])
            assert status == 202
            command = wait_command('lifecycle-run')
            assert command['state'] == 'completed' and command['result']['count'] == 0
            status, raw = get(prefix + '/rules', True, {**lifecycle['run_input'], 'idempotency_key': 'lifecycle-delete'}, method='DELETE')
            assert status == 202 and json.loads(raw)['kind'] == 'delete'
            deletion = wait_command('lifecycle-delete')
            assert deletion['state'] == 'completed' and deletion['deletion']['stage'] == 'completed' and not deletion.get('rule_id')
        assert not fetch(prefix + '/rules')['items']
        assert fetch(prefix + '/runs?rule_id=' + lifecycle['id'])['total'] == 0
        for key in ('lifecycle-create', 'lifecycle-run'):
            receipt = fetch(command_path + key)
            assert receipt['state'] == 'consumed' and not receipt.get('rule_id') and not receipt.get('result')
        status, _ = get(prefix + '/rules', True, create)
        assert status == 410
        status, raw = get(prefix + '/rules/run', True, lifecycle['run_input'])
        assert status == 202 and json.loads(raw)['state'] == 'consumed'
        tasks = fetch(prefix + '/tasks?domain=quality&limit=30')
        assert not tasks['partial'] and not tasks['items'] and tasks['counts']['total'] == 0, tasks
        lifecycle.setdefault('verified_phases', []).append(phase)

    def check_connection(phase, get, fetch, prefix):
        connection_check(phase, get, fetch, prefix)
        if not (args.quality_scope or args.provider_targets or args.provider_route):
            verify_rule_cleanup(phase, get, fetch, prefix)
        assert get(prefix + '/tasks')[0] == 401
        assert get('/v0/resource/plugins/credential-ops/tasks')[0] == 404
        tasks = fetch(prefix + '/tasks?limit=30')
        assert not tasks['partial'] and len(tasks['items']) <= 30
        for task in tasks['items']:
            from urllib.parse import quote
            detail = fetch(prefix + '/tasks/detail?ref=' + quote(task['ref'], safe=''))
            assert detail['ref'] == task['ref']
        task_checks.append({'phase': phase, 'total': tasks['counts']['total'],
                            'active': tasks['counts']['active'], 'protected_status': 401,
                            'public_business_status': 404, 'partial': False})

    def cleanup(get, fetch):
        from urllib.parse import quote
        from smoke_rule_deletion import delete_rule

        # These closures only address this check's fresh, unpublished network namespace.
        prefix = smoke.PREFIX
        def request(route, payload=None, method=None, allowed=(200, 202)):
            status, raw = get(route, True, payload, method=method)
            assert status in allowed, (route, status)
            return json.loads(raw)

        rules = fetch(prefix + '/rules')['items']
        for rule in rules:
            delete_rule(prefix, request, rule, 'cleanup-' + rule['id'])
        assert not fetch(prefix + '/rules')['items']
        history = request(prefix + '/runs/history', method='DELETE')
        assert history['kept'] == 0 and fetch(prefix + '/runs')['total'] == 0
        credentials = '/v8/management/credentials'
        names = [file['name'] for file in fetch(credentials)['files'] if file.get('name') and not file.get('runtime_only')]
        for name in names:
            request(credentials + '?name=' + quote(name, safe=''), method='DELETE')
        groups = 0
        families = ('codex', 'claude', 'openai-compatibility') if args.provider_targets else ('codex',) if args.quality_scope or args.provider_route else ()
        for family in families:
            route = '/v8/management/config/api-keys/' + family
            entries = fetch(route) or []
            if entries:
                groups += len(entries)
                request(route, [], 'PUT')
                assert not fetch(route)
        assert not [file for file in fetch(credentials)['files'] if file.get('name') and not file.get('runtime_only')]
        return {'rules_deleted': len(rules), 'manual_runs_deleted': history['deleted'], 'credential_files_deleted': len(names),
                'provider_groups_removed': groups, 'final_rules': 0, 'final_runs': 0, 'final_file_credentials': 0}

    smoke.check_backend_connection = check_connection
    try:
        options = {}
        if args.provider_route:
            from smoke_provider_route import RouteFixture
            options['provider_fixture'] = RouteFixture
        smoke.check(args.package.resolve(), args.output.resolve(), quality_scope=args.quality_scope,
                    provider_targets=args.provider_targets or args.provider_route, cleanup=cleanup, **options)
    finally:
        smoke.HOST = previous_host
        smoke.docker = invoke
        smoke.check_backend_connection = connection_check
    report = json.loads(args.output.read_text())
    report.update(baseline, image_id=image_id)
    report['unified_task_queries'] = task_checks
    if lifecycle:
        assert lifecycle['verified_phases'] == ['load', 'restart']
        report['rule_lifecycle_cleanup'] = {'phases': lifecycle['verified_phases'],
                                            'commands_consumed_without_payload': True,
                                            'replay_did_not_create_work': True}
    args.output.write_text(json.dumps(report, indent=2) + '\n')


if __name__ == '__main__':
    main()
