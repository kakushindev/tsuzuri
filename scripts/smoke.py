"""Shared helpers for the PostgreSQL smoke scripts run by test-bootstrap.sh."""
import json
import os
import subprocess
import sys
import tempfile
from urllib.error import HTTPError
from urllib.request import Request, urlopen

binary = sys.argv[1]
runtime_url = sys.argv[2]
owner_url = os.environ['DATABASE_URL']
base = os.environ['BASE_URL']
secrets = []  # values that must never appear in the database dump or logs


def cli(*args, stdin='', database=owner_url, succeeds=True):
    r = subprocess.run([binary, *map(str, args)], input=stdin, capture_output=True, text=True,
                       env=dict(os.environ, DATABASE_URL=database))
    assert (r.returncode == 0) == succeeds, (args, r.stdout, r.stderr)
    return r.stdout


def sql(text, *, database=owner_url, succeeds=True):
    r = subprocess.run(['psql', database, '-XAtq', '-v', 'ON_ERROR_STOP=1', '-c', text],
                       capture_output=True, text=True)
    assert (r.returncode == 0) == succeeds, (text, r.stdout, r.stderr)
    return r.stdout.strip()


def call(method, path, body=None, *, cookie=None, csrf=None, bearer=None, origin=base,
         content_type='application/json', raw=None):
    headers = {}
    data = raw
    if body is not None:
        data = json.dumps(body).encode()
    if data is not None and content_type:
        headers['Content-Type'] = content_type
    if origin:
        headers['Origin'] = origin
    if cookie:
        headers['Cookie'] = f'tsuzuri_session={cookie}'
    if csrf:
        headers['X-CSRF-Token'] = csrf
    if bearer:
        headers['Authorization'] = f'Bearer {bearer}'
    request = Request(base + path, data=data, method=method, headers=headers)
    try:
        response = urlopen(request, timeout=10)
    except HTTPError as error:
        response = error
    with response:
        text = response.read()
        payload = json.loads(text) if text else None
        if not path.startswith('/api/v1/openapi.json'):
            assert set(payload) == {'meta', 'data', 'error'}, payload
            assert payload['meta']['requestId'] == response.headers['X-Request-ID']
            assert response.headers['Cache-Control'] == 'private, no-store'
            assert (payload['error'] is None) == (response.status < 400), payload
        return response.status, payload, response.headers


def expect(status, code, result):
    got, payload, _ = result
    assert got == status, (status, code, payload)
    if code:
        assert payload['data'] is None and payload['error']['code'] == code, payload
    return payload


class User:
    def __init__(self, email, password):
        status, payload, headers = call('POST', '/api/v1/session', {'email': email, 'password': password})
        assert status == 200, payload
        cookie = headers['Set-Cookie']
        attrs = {a.strip().split('=')[0].lower() for a in cookie.split(';')}
        assert {'httponly', 'secure', 'path', 'max-age'} <= attrs and 'samesite=strict' in cookie.lower(), cookie
        self.cookie = cookie.split(';')[0].split('=', 1)[1]
        self.csrf = payload['data']['csrfToken']
        self.identity = payload['data']['identity']
        secrets.extend([self.cookie, self.csrf])

    def get(self, path, **kw):
        return call('GET', path, cookie=self.cookie, **kw)

    def send(self, method, path, body=None, *, csrf=True, **kw):
        return call(method, path, body, cookie=self.cookie, csrf=self.csrf if csrf else None, **kw)


def openapi(**kw):
    status, spec, _ = call('GET', '/api/v1/openapi.json', **kw)
    assert status == 200 and spec['openapi'].startswith('3.1')
    return spec


def apply_json(kind, config, **opts):
    """Apply an inline schema/policy document through the operator CLI."""
    with tempfile.NamedTemporaryFile(mode='w', suffix='.json') as temp:
        json.dump(config, temp)
        temp.flush()
        return cli(kind, 'apply', temp.name, **opts)


def read_policy(role, collection, fields, rows=None):
    read = {'fields': fields}
    if rows:
        read['rows'] = rows
    return {'role': role, 'collection': collection, 'read': read}
