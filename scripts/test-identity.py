"""Identity/policy matrix against the running API and disposable database.

Called by test-bootstrap.sh after test-enrollment.py. Leaves an active editor
account (E2E_EDITOR_EMAIL / E2E_EDITOR_PASSWORD) for the Studio E2E.
"""
import json
import os
from pathlib import Path
import subprocess
import sys

from smoke import User, call, cli, expect, openapi, owner_url, secrets

api_log = sys.argv[3]
admin_email, admin_password = 'admin@example.test', 'admin-password-0001'
editor_email, editor_password = os.environ['E2E_EDITOR_EMAIL'], os.environ['E2E_EDITOR_PASSWORD']
publisher_email, publisher_password = 'publisher@example.test', 'publisher-password-01'
secrets.extend([admin_password, editor_password, publisher_password])


def fields(result):
    status, payload, _ = result
    assert status == 200, payload
    return {c['name']: {f['name']: f['writable'] for f in c['fields']} for c in payload['data']['collections']}


def paths(**kw):
    return set(openapi(**kw)['paths'])


# Bootstrap: one-time CLI action with no HTTP equivalent.
cli('account', 'bootstrap', admin_email, stdin='short\n', succeeds=False)
cli('account', 'bootstrap', admin_email, stdin=admin_password + '\n')
cli('account', 'bootstrap', 'second@example.test', stdin=admin_password + '\n', succeeds=False)

# Login hardening.
expect(403, 'forbidden', call('POST', '/api/v1/session', {'email': admin_email, 'password': admin_password}, origin=None))
expect(403, 'forbidden', call('POST', '/api/v1/session', {'email': admin_email, 'password': admin_password}, origin='https://evil.example'))
bad = expect(401, 'unauthorized', call('POST', '/api/v1/session', {'email': admin_email, 'password': 'wrong-password-123'}))
unknown = expect(401, 'unauthorized', call('POST', '/api/v1/session', {'email': 'nobody@example.test', 'password': 'wrong-password-123'}))
assert bad['error']['message'] == unknown['error']['message']  # no account enumeration
expect(422, 'validation_failed', call('POST', '/api/v1/session', {'email': admin_email, 'password': admin_password, 'extra': 1}))
expect(415, 'unsupported_media_type', call('POST', '/api/v1/session', raw=b'email=x', content_type='application/x-www-form-urlencoded'))
expect(401, 'unauthorized', call('GET', '/api/v1/session'))

admin = User(admin_email, admin_password)
assert admin.identity == {**admin.identity, 'email': admin_email, 'role': 'admin', 'credential': 'session'}

# Admin-provisioned accounts; CSRF and validation.
expect(403, 'csrf_failed', admin.send('POST', '/api/v1/accounts', {'email': editor_email, 'role': 'editor', 'password': editor_password}, csrf=False))
invalid = expect(422, 'validation_failed', admin.send('POST', '/api/v1/accounts', {'email': 'x@example.test', 'role': 'editor', 'password': 'short'}))
assert 'password' in invalid['error']['details']['fields']
expect(422, 'validation_failed', admin.send('POST', '/api/v1/accounts', {'email': 'x@example.test', 'role': 'owner', 'password': editor_password}))
editor_account = expect(200, None, admin.send('POST', '/api/v1/accounts', {'email': editor_email, 'role': 'editor', 'password': editor_password}))['data']
expect(200, None, admin.send('POST', '/api/v1/accounts', {'email': publisher_email, 'role': 'publisher', 'password': publisher_password}))
expect(200, None, admin.send('POST', '/api/v1/accounts', {'email': 'throttled@example.test', 'role': 'editor', 'password': editor_password}))
expect(409, 'conflict', admin.send('POST', '/api/v1/accounts', {'email': editor_email.upper(), 'role': 'editor', 'password': editor_password}))
page = expect(200, None, admin.get('/api/v1/accounts?limit=2'))
assert len(page['data']) == 2 and page['meta']['pagination']['hasMore'] is True
rest = expect(200, None, admin.get('/api/v1/accounts?limit=2&cursor=' + page['meta']['pagination']['nextCursor']))
assert rest['meta']['pagination'] == {**rest['meta']['pagination'], 'hasMore': False, 'nextCursor': None}
emails = [a['email'] for a in page['data'] + rest['data']]
assert len(emails) == len(set(emails)) == 4

# Last active admin cannot be removed.
admin_id = admin.identity['accountId']
expect(409, 'conflict', admin.send('PATCH', f'/api/v1/accounts/{admin_id}', {'disabled': True}))
expect(409, 'conflict', admin.send('PATCH', f'/api/v1/accounts/{admin_id}', {'role': 'editor'}))

editor = User(editor_email, editor_password)
publisher = User(publisher_email, publisher_password)
expect(403, 'forbidden', editor.get('/api/v1/accounts'))
expect(403, 'forbidden', editor.send('POST', '/api/v1/accounts', {'email': 'y@example.test', 'role': 'admin', 'password': editor_password}))

# Schema matrix: visibility and writability come only from policies.
assert fields(call('GET', '/api/v1/schema')) == {'articles': {'id': False, 'title': False}}
assert fields(editor.get('/api/v1/schema')) == {'articles': {'id': False, 'title': True, 'body': True, 'restricted': False}}
assert fields(publisher.get('/api/v1/schema')) == {'articles': {'id': False, 'title': True, 'body': True, 'restricted': True}}
assert fields(admin.get('/api/v1/schema')) == {}  # admin has no implicit content access

anonymous_paths = paths()
assert '/api/v1/schema' in anonymous_paths and not {'/api/v1/accounts', '/api/v1/tokens'} & anonymous_paths
assert '/api/v1/tokens' in paths(cookie=editor.cookie) and '/api/v1/accounts' not in paths(cookie=editor.cookie)
assert '/api/v1/accounts' in paths(cookie=admin.cookie)

# Scoped read tokens: read-only, owner's current role, revocable.
expect(403, 'csrf_failed', editor.send('POST', '/api/v1/tokens', {'name': 'site'}, csrf=False))
created = expect(200, None, editor.send('POST', '/api/v1/tokens', {'name': 'site', 'collections': ['articles']}))['data']
token, token_id = created['secret'], created['token']['id']
secrets.append(token)
assert created['token']['collections'] == ['articles']
scoped_out = expect(200, None, editor.send('POST', '/api/v1/tokens', {'name': 'other', 'collections': ['authors']}))['data']
secrets.append(scoped_out['secret'])
assert fields(call('GET', '/api/v1/schema', bearer=scoped_out['secret'])) == {}
assert fields(call('GET', '/api/v1/schema', bearer=token)) == {'articles': {'id': False, 'title': False, 'body': False, 'restricted': False}}
session_view = expect(200, None, call('GET', '/api/v1/session', bearer=token))['data']
assert session_view['identity']['credential'] == 'read_token' and 'csrfToken' not in session_view
expect(403, 'forbidden', call('POST', '/api/v1/tokens', {'name': 'minted'}, bearer=token))
expect(403, 'forbidden', call('DELETE', '/api/v1/session', bearer=token))
expect(401, 'unauthorized', call('GET', '/api/v1/schema', cookie=editor.cookie, bearer=token))
expect(401, 'unauthorized', call('GET', '/api/v1/schema', bearer='tsz_' + 'A' * 43))
listing = expect(200, None, editor.get('/api/v1/tokens'))
assert {t['id'] for t in listing['data']} >= {token_id} and 'secret' not in json.dumps(listing['data'])
assert listing['meta']['pagination']['hasMore'] is False
expect(404, 'not_found', publisher.send('DELETE', f'/api/v1/tokens/{token_id}'))  # not the owner

# Role and policy changes apply on the next request, for sessions and tokens.
editor_id = editor_account['id']
expect(200, None, admin.send('PATCH', f'/api/v1/accounts/{editor_id}', {'role': 'publisher'}))
assert fields(editor.get('/api/v1/schema'))['articles']['restricted'] is True
assert set(fields(call('GET', '/api/v1/schema', bearer=token))['articles']) == {'id', 'title', 'body', 'restricted'}
expect(200, None, admin.send('PATCH', f'/api/v1/accounts/{editor_id}', {'role': 'editor'}))
assert fields(editor.get('/api/v1/schema'))['articles']['restricted'] is False
narrow = Path('db/fixtures/policies/editor.articles.json')
original = json.loads(narrow.read_text())
narrowed = dict(original, read=dict(original['read'], fields=['id', 'title']), write={'fields': ['title']})
tmp = Path(os.environ['TMPDIR_IDENTITY']) / 'narrow.json'
tmp.write_text(json.dumps(narrowed))
cli('policy', 'apply', str(tmp))
assert fields(editor.get('/api/v1/schema')) == {'articles': {'id': False, 'title': True}}
cli('policy', 'apply', str(narrow))
assert 'body' in fields(editor.get('/api/v1/schema'))['articles']

# Revocation: token, logout, account disable.
expect(200, None, editor.send('DELETE', f'/api/v1/tokens/{token_id}'))
expect(401, 'unauthorized', call('GET', '/api/v1/schema', bearer=token))
second = User(editor_email, editor_password)
status, _, headers = editor.send('DELETE', '/api/v1/session')
assert status == 200 and 'max-age=0' in headers['Set-Cookie'].lower()
expect(401, 'unauthorized', editor.get('/api/v1/session'))
expect(401, 'unauthorized', editor.get('/api/v1/schema'))  # never a silent downgrade to anonymous
assert fields(second.get('/api/v1/schema'))['articles']['body'] is True
expect(200, None, admin.send('PATCH', f'/api/v1/accounts/{editor_id}', {'disabled': True}))
expect(401, 'unauthorized', second.get('/api/v1/schema'))
expect(401, 'unauthorized', call('GET', '/api/v1/schema', bearer=scoped_out['secret']))
expect(401, 'unauthorized', call('POST', '/api/v1/session', {'email': editor_email, 'password': editor_password}))
expect(200, None, admin.send('PATCH', f'/api/v1/accounts/{editor_id}', {'disabled': False}))
expect(401, 'unauthorized', second.get('/api/v1/schema'))  # re-enabling does not resurrect sessions
User(editor_email, editor_password)

# Failed-login throttling (dedicated account so the E2E editor stays usable).
for _ in range(10):
    expect(401, 'unauthorized', call('POST', '/api/v1/session', {'email': 'throttled@example.test', 'password': 'wrong-password-123'}))
throttled = call('POST', '/api/v1/session', {'email': 'throttled@example.test', 'password': editor_password})
expect(429, 'rate_limited', throttled)
assert int(throttled[2]['Retry-After']) > 0

# Secrets are stored hashed and never logged.
dump = subprocess.run(['pg_dump', '--data-only', '--schema=cms', owner_url], capture_output=True, text=True, check=True).stdout
log = Path(api_log).read_text()
for secret in secrets:
    assert secret not in dump, 'plaintext secret in database'
    assert secret not in log, 'secret in API log'
for email in (admin_email, editor_email, publisher_email):
    assert email not in log, 'email in API log'
print('PASS: bootstrap, login hardening, CSRF, accounts, role/policy matrix, scoped tokens, revocation, throttling, secret hygiene')
