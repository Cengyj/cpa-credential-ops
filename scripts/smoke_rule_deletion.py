"""Check the durable rule deletion contract through the synthetic host API."""
import time
from urllib.parse import quote


def rule_inventory(prefix, request):
    rules = []
    while True:
        page = request(prefix + '/rules?limit=100&offset=' + str(len(rules)))
        assert page['offset'] == len(rules)
        rules.extend(page['items'])
        if len(rules) == page['total']:
            return rules
        assert page['items'] and len(rules) < page['total']


def wait_deletion(prefix, request, key):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        receipt = request(prefix + '/rules/commands?idempotency_key=' + quote(key, safe=''))
        assert receipt['idempotency_key'] == key and receipt['kind'] == 'delete'
        if receipt['state'] == 'completed':
            assert receipt['deletion']['stage'] == 'completed' and not receipt.get('rule_id') and not receipt.get('result')
            return receipt
        assert receipt['state'] in ('accepted', 'running'), receipt
        time.sleep(.1)
    raise AssertionError('rule deletion did not reach its durable terminal receipt')


def delete_rule(prefix, request, rule, key):
    accepted = request(prefix + '/rules', {'id': rule['id'], 'revision': rule['revision'],
                                          'idempotency_key': key}, 'DELETE', allowed=(202,))
    assert accepted['kind'] == 'delete' and accepted['idempotency_key'] == key
    wait_deletion(prefix, request, key)
    assert all(row['id'] != rule['id'] for row in rule_inventory(prefix, request))
    assert request(prefix + '/runs?rule_id=' + rule['id'])['total'] == 0
