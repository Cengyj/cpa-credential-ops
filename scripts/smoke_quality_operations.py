"""Exercise current-state quality policy on synthetic credentials in isolated CPA."""
import json
import subprocess
import time

from smoke_rule_deletion import delete_rule, wait_deletion


def verify_operations(prefix, request, restart, root, target, credential, calls):
    models = target['models'][:2]
    name, index = target['auth_id'], target['auth_index']
    phases = []
    fault = {'status': 401, 'error': {'code': 'invalid_api_key', 'message': 'Synthetic upstream rejection'}}

    def plan(outcomes):
        next_plan = root / 'round.next'
        next_plan.write_text(json.dumps({'start': len(calls()), 'outcomes': outcomes, 'emit_text_delta': True}))
        next_plan.replace(root / 'round.json')

    def writes():
        path = root / 'writes.jsonl'
        return [json.loads(line) for line in path.read_text().splitlines()] if path.exists() else []

    def current(rule):
        return next(row for row in request(prefix + '/rules')['items'] if row['id'] == rule['id'])

    def wait_for(read, accept):
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            try:
                value = read()
                if accept(value):
                    return value
            except (subprocess.CalledProcessError, AssertionError, ValueError):
                pass
            time.sleep(.15)
        raise AssertionError('Synthetic CPA state did not converge')

    def finished(run_id):
        return wait_for(lambda: request(prefix + '/runs/detail?id=' + run_id),
                        lambda r: r.get('completed_at') and not r['action_status'].endswith('_pending'))

    def save(label, *, allowed=(200, 202), **extra):
        return request(prefix + '/rules', {
            'name': label, 'object_types': ['oauth'], 'target_scope': 'all_enabled',
            'models': models, 'samples': 2, 'question_id': 'logic-boxes',
            'judge': {'mode': 'deterministic'}, 'parameters': {'max_tokens': 128, 'reasoning_effort': 'high'},
            'action': 'disable_credential', 'auto_restore': True, 'enabled': True, 'activation': 'keep', **extra}, allowed=allowed)

    def run(rule, label, outcomes=None, expected_calls=4, expected_writes=0, recovery=0):
        before, changed = len(calls()), len(writes())
        plan(outcomes or ['4'] * 4)
        saved = current(rule)
        preview = request(prefix + '/rules/scope-preview', saved)
        receipt = request(prefix + '/rules/run', {'id': saved['id'], 'revision': saved['revision']})
        for field in ('count', 'skipped', 'recovery_count'):
            assert preview[field] == receipt[field], (label, preview, receipt)
        assert receipt['recovery_count'] == recovery, (label, receipt)
        rows = []
        if receipt['count']:
            summaries = wait_for(lambda: request(prefix + '/runs?scope_batch_id=' + receipt['scope_batch_id'])['items'],
                                 lambda rows: len(rows) == receipt['count'] + receipt['skipped'] and all(r.get('completed_at') for r in rows))
            rows = [finished(row['id']) for row in summaries if row['status'] != 'skipped']
        assert len(calls()) - before == expected_calls, (label, rows, calls()[before:])
        assert len(writes()) - changed == expected_writes, (label, writes()[changed:])
        phases.append({'phase': label, 'calls': expected_calls, 'writes': expected_writes,
                       'recovery_count': recovery, 'action_status': [r['action_status'] for r in rows]})
        return rows

    def status(disabled):
        request('/v8/management/credentials/status', {'name': name, 'auth_index': index, 'disabled': disabled}, 'PATCH')

    boundary_name = '测' * 42 + 'AB'
    original_create = {'action': 'observe_only', 'auto_restore': False, 'idempotency_key': 'original-name-create'}
    boundary_rule = save(boundary_name, **original_create)
    before_calls, before_writes = len(calls()), len(writes())
    assert len(boundary_name.encode()) == 128 and current(boundary_rule)['name'] == boundary_name
    rejected = request(prefix + '/rules', {**boundary_rule, 'activation': 'keep', 'name': '测' * 43}, 'PUT', allowed=(400,))
    assert rejected['error']['code'] == 'invalid_request' and '128 字节' in rejected['error']['message'], rejected
    saved_boundary = current(boundary_rule)
    assert saved_boundary['revision'] == boundary_rule['revision'] and saved_boundary['name'] == boundary_name
    assert len(calls()) == before_calls and len(writes()) == before_writes
    phases.append({'phase': '128 UTF-8 byte rule name and rejected 129-byte edit', 'accepted_bytes': 128,
                   'rejected_bytes': 129, 'edit_http': 400, 'saved_revision_preserved': True, 'calls': 0, 'writes': 0})
    old_run = {'id': boundary_rule['id'], 'revision': boundary_rule['revision'], 'idempotency_key': 'original-name-run'}
    plan(['4'] * 4)
    request(prefix + '/rules/run', old_run, allowed=(202,))
    old_command = wait_for(lambda: request(prefix + '/rules/commands?idempotency_key=original-name-run'),
                           lambda row: row['state'] == 'completed')
    batch = old_command['result']['scope_batch_id']
    child, = wait_for(lambda: request(prefix + '/runs?scope_batch_id=' + batch)['items'],
                      lambda rows: len(rows) == 1 and rows[0].get('completed_at'))
    assert [s['quality_verdict'] for s in child['samples']] == ['correct'] * 4
    delete_rule(prefix, request, boundary_rule, 'delete-name-boundary')
    replacement = save(boundary_name, **{**original_create, 'idempotency_key': 'replacement-name-create'})
    assert replacement['id'] != old_run['id']
    for after_restart in (False, True):
        if after_restart:
            restart(await_management=True)
        assert save(boundary_name, allowed=(410,), **original_create)['error']['code'] == 'gone'
        consumed = request(prefix + '/rules/run', old_run, allowed=(202,))
        assert consumed['state'] == 'consumed' and not consumed.get('rule_id') and not consumed.get('result')
        new_copy = current(replacement)
        assert new_copy['revision'] == replacement['revision'] and not new_copy.get('last_scope_batch') and not new_copy.get('handling')
        assert request(prefix + '/runs?rule_id=' + replacement['id'])['total'] == 0
        assert request(prefix + '/runs/detail?id=' + child['id'], allowed=(404,))['error']['code'] == 'not_found'
        assert request(prefix + '/tasks/detail?ref=quality_run:' + child['id'], allowed=(404,))['error']['code'] == 'task_not_found'
        assert len(calls()) == before_calls + 4 and len(writes()) == before_writes
    delete_rule(prefix, request, replacement, 'delete-replacement-name')
    phases.append({'phase': 'same-name rule after deletion and original command replay', 'original_rule': old_run['id'],
                   'replacement_rule': replacement['id'], 'original_batch': batch, 'original_run': child['id'],
                   'original_calls': 4, 'replayed_calls': 0, 'writes': 0, 'old_create_http': 410,
                   'old_run_state': 'consumed', 'replacement_runs': 0, 'checked_after_restart': True})

    owner = save('Answer owner A')
    peer = save('Error-only peer B', target_scope='all_credentials', action='observe_only', auto_restore=False,
                question_id='custom', prompt='Explain this synthetic fixture.', judge={'mode': 'manual'},
                upstream_error_actions={'unauthorized': 'disable_credential'})
    first, = run(owner, 'answer owner disables', ['4', '4', '4', '5'], expected_writes=1)
    original = current(owner)['handling'][0]['action_id']
    observed, = run(peer, 'peer reads disabled without ownership', recovery=0)
    assert all(s['quality_verdict'] == 'unknown' for s in observed['samples'])
    assert current(owner)['handling'][0]['action_id'] == original and not current(peer).get('handling')
    assert all(c['disabled'] for c in calls()[-4:])
    upgraded, = run(peer, 'peer upstream error overrides owner recovery', [fault], expected_calls=1)
    assert upgraded['upstream_condition'] == 'unauthorized'
    retained, = current(owner)['handling']
    assert retained['action_id'] == original and retained['answer_owner_rule_id'] == owner['id']
    assert retained['error_source']['rule_id'] == peer['id'] and retained['error_source']['run_id'] == upgraded['id']
    run(owner, 'owner excluded by peer error', expected_calls=0)
    run(peer, 'peer excluded by its error', expected_calls=0)
    restart()
    wait_for(lambda: request(prefix + '/settings'), lambda v: v['capabilities']['management_session'])
    run(owner, 'restart preserves error precedence', expected_calls=0)

    # No plugin refresh or acknowledgement between CPA enablement and submission.
    status(False)
    plan(['4'] * 4)
    before, changed = len(calls()), len(writes())
    receipt = request(prefix + '/runs', {'auth_id': name, 'provider': target['provider'], 'models': [models[0]],
                                       'samples': 1, 'question_id': 'logic-boxes', 'judge': {'mode': 'manual'},
                                       'idempotency_key': 'operations-manual-current-enable'})
    manual = finished(receipt['run_id'])
    assert manual['status'] == 'completed' and len(calls()) == before + 1 and len(writes()) == changed, manual
    assert not current(owner).get('handling')
    run(owner, 'enabled object reselected by current scope')

    delete_on_error = save('Recovery with a separate delete policy', upstream_error_actions={'unauthorized': 'delete_credential'})
    run(delete_on_error, 'answer disables before a recovery error', ['4', '4', '4', '5'], expected_writes=1)
    attempted, = run(delete_on_error, '401 on the already disabled object performs no deletion', [fault],
                     expected_calls=1, recovery=1)
    assert attempted['action_status'] == 'credential_kept_disabled'
    original_marker, = current(delete_on_error)['handling']
    assert original_marker['state'] == 'disabled' and not original_marker.get('error_source')
    restart(await_management=True)
    reopened_marker, = current(delete_on_error)['handling']
    assert reopened_marker['action_id'] == original_marker['action_id'] and not reopened_marker.get('error_source')
    recovered, = run(delete_on_error, 'same answer owner restores after restart and a fresh complete pass',
                     expected_writes=1, recovery=1)
    assert recovered['action_status'] == 'credential_restored'
    delete_rule(prefix, request, delete_on_error, 'delete-recovery-error-fixture')

    limited = save('One complete round retained', action='observe_only', auto_restore=False, max_results=4)
    command_key = 'one-window-first-command'
    command_body = {'id': limited['id'], 'revision': limited['revision'], 'idempotency_key': command_key}
    command_route = prefix + '/rules/commands?idempotency_key=' + command_key
    plan(['4'] * 4)
    assert request(prefix + '/rules/run', command_body, allowed=(202,))['state'] == 'accepted'
    first_command = wait_for(lambda: request(command_route), lambda row: row['state'] == 'completed')
    first_batch = first_command['result']['scope_batch_id']
    first_child, = wait_for(lambda: request(prefix + '/runs?scope_batch_id=' + first_batch)['items'],
                            lambda rows: len(rows) == 1 and rows[0].get('completed_at'))
    run(limited, 'count retention removes the first round and its navigation')
    expired_command = wait_for(lambda: request(command_route), lambda row: row.get('results_cleared'))
    assert expired_command['result']['count'] == 1 and not expired_command['result'].get('scope_batch_id')
    assert request(prefix + '/runs/detail?id=' + first_child['id'], allowed=(404,))['error']['code'] == 'not_found'
    before_replay = len(calls())
    assert request(prefix + '/rules/run', command_body, allowed=(202,)) == expired_command
    assert len(calls()) == before_replay
    delete_rule(prefix, request, limited, 'delete-count-retention-fixture')
    for question in ('visual-pelican-html', 'custom'):
        error_rule = save('Error without reference ' + question, action='observe_only', auto_restore=False,
                          question_id=question, **({'prompt': 'Synthetic no-answer prompt'} if question == 'custom' else {}),
                          judge={'mode': 'manual'}, upstream_error_actions={'unauthorized': 'disable_credential'})
        run(error_rule, question + ' error stops early', [fault], expected_calls=1, expected_writes=1)
        delete_rule(prefix, request, error_rule, 'delete-' + question)
        target_now = next(t for t in request(prefix + '/targets')['items'] if t['auth_id'] == name)
        assert target_now['manual_disabled'] and not target_now.get('error_policy_block') and not current(owner).get('handling')
        run(owner, 'all-enabled scope excludes the still disabled CPA credential', expected_calls=0)
        inspected, = run(peer, 'surviving all-credentials rule may inspect disabled CPA credential')
        assert inspected['config']['auth_id'] == name and all(c['disabled'] for c in calls()[-4:])
        status(False)
        run(owner, 'current enable admits object without deleted-rule evidence')

    # Same entry, new current content: retain answer owner but freeze this round anew.
    run(owner, 'answer suspension before content update', ['5', '4', '4', '4'], expected_writes=1)
    action = current(owner)['handling'][0]['action_id']
    request('/v8/management/credentials?name=' + name,
            {**credential('replacement'), 'disabled': True})
    wait_for(lambda: request(prefix + '/targets')['items'],
             lambda rows: any(r['auth_id'] == name and r.get('email') == 'replacement@example.test' and r['manual_disabled'] for r in rows))
    assert current(owner)['handling'][0]['action_id'] == action
    restored, = run(owner, 'same-entry account replacement uses fresh snapshot', expected_writes=1, recovery=1)
    assert restored['action_status'] == 'credential_restored' and restored['credential_email'] == 'replacement@example.test'
    assert restored['config']['managed_probe']['fingerprint'] != first['config']['managed_probe']['fingerprint']
    assert all(c['disabled'] for c in calls()[-4:])

    run(owner, 'answer suspension before unobserved toggle', ['5', '4', '4', '4'], expected_writes=1)
    action = current(owner)['handling'][0]['action_id']
    status(False)
    status(True)
    assert current(owner)['handling'][0]['action_id'] == action
    run(owner, 'unobserved enable-disable keeps ownership', expected_writes=1, recovery=1)
    assert not json.loads((root / 'auths' / name).read_text()).get('disabled')

    # Ambiguous protocol evidence cannot authorize any credential mutation.
    for action in ('disable_credential', 'delete_credential'):
        strict = save('Ambiguous evidence ' + action, action=action, auto_restore=False)
        for outcome in ('duplicate_status_wrong', 'completion_after_done', 'incomplete_details_wrong', 'joined_ids_wrong'):
            row, = run(strict, action + ' rejects ' + outcome, [outcome] * 4)
            assert all(s['quality_verdict'] == 'unknown' and s['execution_status'] != 'completed'
                       and not s.get('upstream_condition') for s in row['samples']), row
            assert (root / 'auths' / name).is_file() and not json.loads((root / 'auths' / name).read_text()).get('disabled')
    run(owner, 'suspension before ambiguous recovery evidence', ['5', '4', '4', '4'], expected_writes=1)
    for outcome in ('duplicate_status_correct', 'incomplete_details_correct', 'joined_ids_correct'):
        row, = run(owner, outcome + ' cannot restore', [outcome] * 4, recovery=1)
        assert all(s['quality_verdict'] == 'unknown' for s in row['samples'])
        assert json.loads((root / 'auths' / name).read_text())['disabled']
    run(owner, 'fresh unambiguous full round restores', expected_writes=1, recovery=1)
    # One accepted dispatch loses its response. Query by the original key and
    # compare call counts before and after clearing history and another start.
    saved = current(owner)
    key = 'lost-dispatch-before-history-clear'
    command_path = prefix + '/rules/commands?idempotency_key=' + key
    task_path = prefix + '/tasks/detail?ref=rule_command:' + key
    body = {'id': saved['id'], 'revision': saved['revision'], 'idempotency_key': key}
    start = len(calls())
    plan(['4'] * 4)
    request(prefix + '/rules/run', body, allowed=(202,), discard_reply=True)
    command = wait_for(lambda: request(command_path), lambda r: r['state'] == 'completed')
    batch = command['result']['scope_batch_id']
    entry, = wait_for(lambda: request(prefix + '/runs?scope_batch_id=' + batch)['items'],
                      lambda rows: len(rows) == 1 and rows[0]['action_status'] == 'observe_only' and rows[0].get('completed_at'))
    assert len(calls()) == start + 4
    cleared = request(prefix + '/rules/run-history', method='DELETE')
    assert cleared['deleted'] > 0 and cleared['kept'] == 0, cleared
    for cycle in range(2):
        if cycle:
            restart(await_management=True)
        prior = request(command_path)
        assert prior['state'] == 'completed' and prior.get('results_cleared') and prior['result']['count'] == 1, prior
        assert not prior['result'].get('run_id') and not prior['result'].get('scope_batch_id')
        projected = request(task_path)
        assert not projected.get('related_refs') and '检测记录已清理' in projected['summary'], projected
        assert request(prefix + '/runs/detail?id=' + entry['id'], allowed=(404,))['error']['code'] == 'not_found'
        assert request(prefix + '/rules/run', body, allowed=(202,)) == prior
        assert len(calls()) == start + 4
    recovered_call_count = len(calls()) - start
    manual_sequence = verify_manual_sequence(prefix, request, root, target, calls, writes)
    judged = verify_independent_judge(prefix, request, name, models[0], credential, calls, writes, wait_for)
    return {'phases': phases, 'lost_dispatch_calls': recovered_call_count,
            'manual_sequence': manual_sequence, 'independent_judge': judged, 'dispatch_history_clear': cleared,
            'receipt_after_clear': prior, 'manual_after_cpa_enable_without_refresh': manual['id'],
            'cross_rule_error_source': retained['error_source'], 'model_calls': len(calls()),
            'plugin_writes': writes(), 'temporary_enable_for_probe': False}


def verify_independent_judge(prefix, request, subject_id, model, credential, calls, writes, wait):
    for account in ('control', 'judge'):
        request('/v8/management/credentials?name=' + account + '.json', credential(account))
    required = {subject_id, 'control.json', 'judge.json'}
    targets = wait(lambda: request(prefix + '/targets')['items'],
                   lambda rows: required <= {row['auth_id'] for row in rows if model in row['models']})
    assert len({row['email'] for row in targets if row['auth_id'] in required}) == 3
    judge = {'mode': 'llm', 'auth_id': 'judge.json', 'provider': 'codex', 'model': model}
    config = {'auth_id': subject_id, 'provider': 'codex', 'models': [model], 'samples': 1, 'question_id': 'logic-boxes',
              'judge': judge, 'control_auth_id': 'control.json', 'control_provider': 'codex', 'parameters': {'stream': True}}
    before, old_writes = len(calls()), writes()
    old_total = request(prefix + '/runs')['total']
    conflict = request(prefix + '/runs', {**config, 'judge': {**judge, 'auth_id': subject_id}}, allowed=(400,))
    assert conflict['error'] and len(calls()) == before
    # Public SDK callbacks expose no independent comparison identity for OAuth
    # files. Distinct email, file, and auth index alone cannot authorize judging.
    outcomes = {}
    for dependency, plan in [('judge', config), ('control', {**config, 'judge': {'mode': 'deterministic'}})]:
        rejection = request(prefix + '/runs', plan, allowed=(409,))['error']
        assert rejection['code'] == 'blocked' and f'independent {dependency} identity' in rejection['message'], rejection
        outcomes[dependency] = {'http': 409, 'reason': rejection['message']}
    assert len(calls()) == before and writes() == old_writes and request(prefix + '/runs')['total'] == old_total
    return {'distinct_files': sorted(required), 'shared_judge_identity_http': 400, 'unverified_dependencies': outcomes,
            'accepted_runs': 0, 'model_calls': 0, 'credential_writes': 0}


def verify_policy_transition(prefix, request, restart, root, calls):
    def wait(read, ready):
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline:
            value = read()
            if ready(value):
                return value
            time.sleep(.05)
        raise AssertionError('synthetic policy checkpoint did not arrive')

    route_path = '/v8/management/config/api-keys/codex'
    model = 'quality-check-fixture'
    token = 'offline-policy-fixture-key'
    groups = [{'name': 'State check', 'base-url': 'http://127.0.0.1:18887/v1',
               'models': [{'name': model, 'alias': model}], 'keys': [{'api-key': token}]}]
    def config_writes():
        path = root / 'writes.jsonl'
        return [json.loads(line) for line in path.read_text().splitlines()] if path.is_file() else []
    def route_enabled():
        group, = request(route_path)
        route, = group['keys']
        return '*' not in (route.get('excluded-models') or [])
    request(route_path, groups, 'PUT')
    phases = []
    for mode in ('release', 'kill'):
        routes = wait(lambda: request(prefix + '/targets')['items'],
                      lambda rows: any(t.get('provider_name') == 'State check' and model in t['models'] for t in rows))
        route = next(t for t in routes if t.get('provider_name') == 'State check')
        key = 'verify-policy-' + mode
        rule = request(prefix + '/rules', {'name': key, 'models': [model], 'samples': 1,
                       'auth_id': route['auth_id'], 'provider': route['provider'], 'target_scope': 'single',
                       'expected_target_object_type': 'provider', 'target_auth_index': route['auth_index'], 'object_types': ['provider'],
                       'question_id': 'logic-boxes', 'judge': {'mode': 'deterministic'},
                       'action': 'disable_credential', 'activation': 'keep', 'enabled': True})
        before, writes_before = len(calls()), len(config_writes())
        (root / 'round.json').write_text(json.dumps({'start': before, 'outcomes': ['5'], 'provider_keys': {'Bearer ' + token: 'route'}}))
        (root / 'policy-read-entered').unlink(missing_ok=True)
        (root / 'hold-policy.json').write_text(json.dumps({'calls': before + 1, 'rule': rule['id']}))
        request(prefix + '/rules/run', {'id': rule['id'], 'revision': rule['revision'], 'idempotency_key': key},
                allowed=(202,), discard_reply=True)
        wait(lambda: (root / 'policy-read-entered').is_file(), bool)
        cmd = request(prefix + '/rules/commands?idempotency_key=' + key)
        run_id = cmd['result']['run_id']
        detail = prefix + '/runs/detail?id=' + run_id
        task = prefix + '/tasks/detail?ref=quality_run:' + run_id
        during = request(detail)
        projected = request(task)
        assert during['completed_at'] and during['action_status'] == 'policy_check_pending', during['action_status']
        assert projected['active'] and projected['stage'] == 'policy_check_pending' and not projected.get('completed_at')
        assert route_enabled()
        cleared = request(prefix + '/rules/run-history', method='DELETE')
        assert cleared['kept'] == 1 and request(detail)['samples'] == during['samples']
        if mode == 'release':
            (root / 'hold-policy.json').unlink()
            final = wait(lambda: request(detail), lambda row: row['action_status'] == 'credential_suspended')
            assert not route_enabled() and not request(task)['active']
            assert config_writes()[writes_before:] == [{'method': 'PUT', 'conditional': True, 'cpa_status': 200}]
            request(route_path, groups, 'PUT')
        else:
            restart(await_management=True, kill=True)
            final = request(detail)
            assert final['action_status'] == 'policy_check_interrupted'
            assert final['samples'] == during['samples'] and len(config_writes()) == writes_before and route_enabled()
            assert not request(task)['active'] and request(task)['needs_attention']
        assert len(calls()) == before + 1
        phases.append({'mode': mode, 'rule_id': rule['id'], 'run_id': run_id, 'dispatch_key': key,
                       'status_during_check': during['action_status'], 'clear_while_checking': cleared,
                       'final_status': final['action_status'], 'samples': len(final['samples'])})
    return {'phases': phases, 'fake_model_calls': len(calls()), 'plugin_config_writes': config_writes(), 'admin_reenabled_routes': 1}


def verify_queued_interruption(prefix, request, restart, root, targets, calls, mutations):
    # One blocked sample owns the only worker. The queued command uses a different credential.
    owner, queued = sorted(targets, key=lambda target: target['auth_id'])
    assert owner['auth_id'] != queued['auth_id'] and owner['email'] != queued['email']
    assert not calls() and not mutations()

    def submit(target, key):
        return request(prefix + '/runs', {'auth_id': target['auth_id'], 'provider': target['provider'],
                       'expected_object_type': 'oauth', 'expected_auth_index': target['auth_index'],
                       'models': target['models'][:1], 'samples': 1, 'question_id': 'logic-boxes',
                       'judge': {'mode': 'manual'}, 'parameters': {'stream': True}, 'idempotency_key': key},
                       allowed=(202,))['run_id']

    def run_detail(run_id):
        return request(prefix + '/runs/detail?id=' + run_id)

    def task_detail(run_id):
        return request(prefix + '/tasks/detail?ref=quality_run:' + run_id)

    hold = root / 'hold-sample'
    hold.touch()
    plan = {'start': 0, 'accounts': {target['email']: ['4'] * 8 for target in targets}, 'hold_sample': 1, 'emit_text_delta': True}
    (root / 'round.json').write_text(json.dumps(plan))
    held_id = submit(owner, 'occupied-worker')
    deadline = time.monotonic() + 15
    while not (root / 'sample-entered').is_file():
        if time.monotonic() >= deadline:
            raise AssertionError('the first submitted run never entered the synthetic upstream barrier')
        time.sleep(.05)
    pending_id = submit(queued, 'queued-before-kill')
    assert held_id != pending_id and run_detail(held_id)['status'] == 'running'
    assert [call['account'] for call in calls()] == [owner['email']]
    before, projection = run_detail(pending_id), task_detail(pending_id)
    assert before['status'] == 'queued' and not before.get('completed_at') and not before.get('samples')
    assert projection['status'] == 'queued' and projection['active'] and not projection['outcome_unknown']
    assert request(prefix + '/runs/detail?idempotency_key=queued-before-kill')['id'] == pending_id
    observations = []
    for mode in ('SIGKILL', 'graceful restart'):
        restart(await_management=True, kill=mode == 'SIGKILL')
        hold.unlink(missing_ok=True)
        source, projected = run_detail(pending_id), task_detail(pending_id)
        assert source['id'] == pending_id and source['status'] == 'interrupted' and source['interrupted_before_dispatch'] is True
        assert source['completed_at'] and not source.get('samples') and '未派发' in source['error']
        assert projected['ref'] == 'quality_run:' + pending_id and projected['status'] == 'interrupted'
        assert projected['outcome_unknown'] is False and projected['active'] is False and projected['needs_attention'] is True
        assert '未派发' in projected['summary'] and request(prefix + '/runs/detail?idempotency_key=queued-before-kill')['id'] == pending_id
        held, held_task = run_detail(held_id), task_detail(held_id)
        assert held['status'] == 'interrupted' and not held.get('interrupted_before_dispatch') and held_task['outcome_unknown'] is True
        assert [call['account'] for call in calls()] == [owner['email']], 'unexpected dispatch or replay after restart'
        assert not mutations(), 'a manual test changed a credential'
        observations.append({'mode': mode, 'same_run_id': True, 'same_receipt': True, 'source_status': source['status'],
                             'interrupted_before_dispatch': source['interrupted_before_dispatch'],
                             'outcome_unknown': projected['outcome_unknown'], 'active': projected['active'],
                             'needs_attention': projected['needs_attention'], 'queued_subject_calls': 0,
                             'held_subject_calls': 1, 'held_run_outcome_unknown': held_task['outcome_unknown']})
    for run_id in (pending_id, held_id):
        assert request(prefix + '/runs', {'id': run_id}, 'DELETE')['ok']
        assert request(prefix + '/runs/detail?id=' + run_id, allowed=(404,))['error']['code'] == 'not_found'
        assert request(prefix + '/tasks/detail?ref=quality_run:' + run_id, allowed=(404,))['error']['code'] == 'task_not_found'
    assert request(prefix + '/tasks?domain=quality')['counts']['total'] == 0
    assert [call['account'] for call in calls()] == [owner['email']] and not mutations()
    # A single rule admits both subjects. Hold one real upstream request while
    # the one-worker host keeps the other child queued, then revoke both.
    model = next(model for model in owner['models'] if model in queued['models'])
    rule = request(prefix + '/rules', {'name': 'Running and queued deletion', 'target_scope': 'all_enabled',
                   'object_types': ['oauth'], 'models': [model], 'samples': 1, 'question_id': 'logic-boxes',
                   'judge': {'mode': 'deterministic'}, 'action': 'observe_only', 'activation': 'keep',
                   'idempotency_key': 'two-children-create'})
    first_call = len(calls())
    (root / 'sample-entered').unlink(missing_ok=True)
    hold.touch()
    (root / 'round.json').write_text(json.dumps({'start': first_call, 'accounts': {t['email']: ['4'] for t in targets},
                                                'hold_sample': 1, 'emit_text_delta': True}))
    run_request = {'id': rule['id'], 'revision': rule['revision'], 'idempotency_key': 'two-children-run'}
    request(prefix + '/rules/run', run_request, allowed=(202,))
    deadline = time.monotonic() + 20
    while not (root / 'sample-entered').is_file():
        if time.monotonic() >= deadline:
            raise AssertionError('accepted rule did not enter the synthetic upstream')
        time.sleep(.05)
    children = request(prefix + '/runs?rule_id=' + rule['id'])['items']
    assert {child['status'] for child in children} == {'running', 'queued'} and len(children) == 2
    assert len(calls()) == first_call + 1
    delete_key = 'delete-running-and-queued'
    request(prefix + '/rules', {**run_request, 'idempotency_key': delete_key}, 'DELETE', allowed=(202,), discard_reply=True)
    before_kill = request(prefix + '/rules/commands?idempotency_key=' + delete_key)
    assert before_kill['kind'] == 'delete' and before_kill['state'] in ('accepted', 'running', 'completed')
    restart(await_management=True, kill=True)
    hold.unlink(missing_ok=True)
    wait_deletion(prefix, request, delete_key)
    assert request(prefix + '/rules/run', run_request, allowed=(202,))['state'] == 'consumed'
    assert not request(prefix + '/rules')['items'] and request(prefix + '/runs?rule_id=' + rule['id'])['total'] == 0
    for child in children:
        assert request(prefix + '/runs/detail?id=' + child['id'], allowed=(404,))['error']['code'] == 'not_found'
        assert request(prefix + '/tasks/detail?ref=quality_run:' + child['id'], allowed=(404,))['error']['code'] == 'task_not_found'
    assert request(prefix + '/tasks?domain=quality')['counts']['total'] == 0
    assert len(calls()) == first_call + 1 and not mutations()
    drained = {'rule': rule['id'], 'children_before_delete': {child['id']: child['status'] for child in children},
               'delete_key': delete_key, 'state_before_sigkill': before_kill['state'], 'state_after_restart': 'completed',
               'dropped_receipt': True, 'upstream_requests': 1, 'extra_requests_after_deletion': 0, 'credential_writes': 0}
    return {'entry': 'authentic plugin POST /runs returned 202 for both independent credentials', 'workers': 1,
            'queued_run_id': pending_id, 'held_run_id': held_id, 'sample_barrier_entered': True,
            'status_before_kill': before['status'], 'projected_before_kill': projection['status'],
            'after_restart': observations, 'credential_mutations_before_cleanup': 0, 'manual_runs_deleted_via_api': 2,
            'delete_running_and_queued_rule': drained}


def verify_manual_sequence(prefix, request, root, target, calls, writes):
    test = {'auth_id': target['auth_id'], 'provider': target['provider'], 'models': target['models'][:1],
            'samples': 3, 'question_id': 'logic-boxes', 'judge': {'mode': 'manual'},
            'parameters': {'reasoning_effort': 'high', 'stream': True}, 'idempotency_key': 'manual-loss-and-cancel'}
    def wait(read, predicate):
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            value = read()
            if predicate(value):
                return value
            time.sleep(.05)
        raise AssertionError('manual execution checkpoint did not arrive')
    trajectory = request(prefix + '/rules/question-preview?id=logic-boxes')
    assert trajectory['answer'] and trajectory['prompt']
    questions = request(prefix + '/questions')['items']
    assert any(q['id'] == 'logic-boxes' for q in questions) and all(not q.get('answer') for q in questions)
    preset = request(prefix + '/presets', {'name': 'Synthetic manual preset', 'config': test})
    assert preset['config']['samples'] == 3 and not preset['config'].get('idempotency_key')
    assert [p['id'] for p in request(prefix + '/presets')['items']] == [preset['id']]
    start, writes_before = len(calls()), len(writes())
    (root / 'hold-sample').touch()
    (root / 'round.json').write_text(json.dumps({'start': start, 'outcomes': ['4', '5', '4'], 'emit_text_delta': True, 'hold_sample': 2}))
    request(prefix + '/runs', test, allowed=(202,), discard_reply=True)
    wait(lambda: (root / 'sample-entered').exists(), bool)
    source = request(prefix + '/runs/detail?idempotency_key=' + test['idempotency_key'])
    run_id = source['id']
    assert source['status'] == 'running' and source['samples'][0]['output'] == '4'
    assert request(prefix + '/runs', test)['run_id'] == run_id
    assert request(prefix + '/runs', {**test, 'samples': 4}, allowed=(409,))['error']['code'] == 'conflict'
    assert request(prefix + '/runs', {'id': run_id}, 'DELETE', allowed=(409,))['error']['code'] == 'conflict'
    cleared = request(prefix + '/runs/history', method='DELETE')
    assert cleared['kept'] == 1 and cleared['deleted'] >= 1, cleared
    request(prefix + '/runs/cancel', {'id': run_id})
    (root / 'hold-sample').unlink()
    end = wait(lambda: request(prefix + '/runs/detail?id=' + run_id), lambda r: r.get('completed_at'))
    assert end['status'] == 'cancelled' and end['samples'][0]['output'] == '4'
    assert len(calls()) == start + 2 and all(c['reasoning_effort'] == 'high' and c['stream'] for c in calls()[start:]), calls()[start:]
    task = request(prefix + '/tasks/detail?ref=quality_run:' + run_id)
    assert not task['active'] and task['status'] == 'cancelled'
    request(prefix + '/runs/review', {'id': run_id, 'sample_index': 0, 'verdict': 'correct', 'note': 'Synthetic reviewer'})
    reviewed = request(prefix + '/runs/detail?id=' + run_id)['samples'][0]
    assert reviewed['review'] == 'correct' and reviewed['review_note'] == 'Synthetic reviewer'
    request(prefix + '/runs', {'id': run_id}, 'DELETE')
    assert request(prefix + '/runs/detail?id=' + run_id, allowed=(404,))['error']['code'] == 'not_found'
    assert request(prefix + '/tasks/detail?ref=quality_run:' + run_id, allowed=(404,))
    assert request(prefix + '/runs', test, allowed=(410,))['error']['code'] == 'gone'
    (root / 'round.json').write_text(json.dumps({'start': len(calls()), 'outcomes': ['4', '5', '4'], 'emit_text_delta': True}))
    fresh = request(prefix + '/runs', {**test, 'idempotency_key': 'manual-new-test'})
    assert fresh['run_id'] != run_id
    result = wait(lambda: request(prefix + '/runs/detail?id=' + fresh['run_id']), lambda r: r.get('completed_at'))
    assert [s['output'] for s in result['samples']] == ['4', '5', '4']
    assert [s['answer_match'] for s in result['samples']] == ['correct', 'incorrect', 'correct']
    assert len(calls()) - start == 5 and len(writes()) == writes_before
    request(prefix + '/presets', {'id': preset['id']}, 'DELETE')
    assert not request(prefix + '/presets')['items']
    return {'cancelled_run': run_id, 'new_run': fresh['run_id'], 'cancelled_after_calls': 2,
            'clear_while_active': cleared, 'review_recorded': True, 'preset_removed': True,
            'old_command_replay_http': 410, 'new_run_calls': 3, 'reasoning_effort_on_wire': 'high',
            'plugin_credential_writes': 0}
