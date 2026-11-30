"""Content-read matrix against the running API and disposable database.

Runs after test-identity.py (editor/publisher accounts exist). Leaves the
articles fixture policies intact for the Studio E2E.
"""
import json
import os
from pathlib import Path
import subprocess
from urllib.parse import quote, urlencode

from smoke import User, apply_json, call, cli, expect, openapi, read_policy, runtime_url, sql

editor = User(os.environ['E2E_EDITOR_EMAIL'], os.environ['E2E_EDITOR_PASSWORD'])
publisher = User('publisher@example.test', 'publisher-password-01')


def items(collection, user=None, **params):
    query = urlencode(params, doseq=True, quote_via=quote)
    path = f'/api/v1/items/{collection}' + (f'?{query}' if query else '')
    return user.get(path) if user else call('GET', path)


def page(collection, user=None, **params):
    return expect(200, None, items(collection, user, **params))


def walk(collection, user=None, **params):
    """Follow cursors to the end; return every item and the page count."""
    out, pages, cursor = [], 0, None
    while True:
        extra = {'cursor': cursor} if cursor else {}
        payload = page(collection, user, **params, **extra)
        meta = payload['meta']['pagination']
        assert meta['hasMore'] == (meta['nextCursor'] is not None), meta
        assert len(payload['data']) <= meta['limit']
        out += payload['data']
        pages += 1
        if not meta['hasMore']:
            return out, pages
        cursor = meta['nextCursor']


def ids(sql_text):
    return {int(x) for x in sql(sql_text).split()}


# --- Runtime role reads only mapped columns, granted by the operator's schema apply.
sql('SELECT id, title, body, restricted FROM reference.articles LIMIT 1', database=runtime_url)
sql('SELECT cover_version_id FROM reference.articles LIMIT 1', database=runtime_url, succeeds=False)
sql('SELECT name FROM reference.authors LIMIT 1', database=runtime_url, succeeds=False)
summary = json.loads(cli('schema', 'sync-grants'))
assert summary, summary

# Editorial enrollment fails closed for anonymous reads until an explicit
# published pointer exists. Seed reviewed fixture revisions for the read matrix.
sql('''INSERT INTO cms.editorial_items(collection,business_id,current_revision,live_values,created_by)
       SELECT 'articles',a.id::text,1,
              jsonb_build_object('id',a.id,'title',a.title,'body',a.body,'restricted',a.restricted),account.id
       FROM reference.articles a CROSS JOIN (SELECT id FROM cms.accounts WHERE email='publisher@example.test') account;
       INSERT INTO cms.editorial_revisions(item_id,revision,values,author_id)
       SELECT item.id,1,jsonb_build_object('title',a.title,'body',a.body,'restricted',a.restricted),item.created_by
       FROM cms.editorial_items item JOIN reference.articles a ON a.id::text=item.business_id
       WHERE item.collection='articles';
       UPDATE cms.editorial_items SET published_revision=1 WHERE collection='articles';''')

# --- Exit gate: duplicate sort values never skip or duplicate rows.
visible = ids('SELECT id FROM reference.articles WHERE NOT restricted')
everything = ids('SELECT id FROM reference.articles')
assert len(visible) > 40 and visible < everything
for sort in ('title', '-title', 'id', '-id'):
    rows, pages = walk('articles', sort=sort, limit=7)
    got = [r['id'] for r in rows]
    assert len(got) == len(set(got)) and set(got) == visible, (sort, len(got), len(visible))
    assert pages == -(-len(visible) // 7)
    titles = [r['title'] for r in rows]
    if sort.endswith('title'):
        assert titles == sorted(titles, reverse=sort.startswith('-'))
assert {r['id'] for r in walk('articles', editor, sort='title', limit=9)[0]} == visible
assert {r['id'] for r in walk('articles', publisher, sort='title', limit=9)[0]} == everything

# Counts honour row predicates, filters and search.
assert page('articles', count='true', limit=1)['meta']['pagination']['total'] == len(visible)
assert 'total' not in page('articles', limit=1)['meta']['pagination']
assert page('articles', publisher, count='true', limit=1)['meta']['pagination']['total'] == len(everything)
digest = ids("SELECT id FROM reference.articles WHERE NOT restricted AND title = 'Research digest'")
filtered = walk('articles', **{'filter[title][eq]': 'Research digest', 'limit': 5, 'sort': '-id'})[0]
assert {r['id'] for r in filtered} == digest
assert [r['id'] for r in filtered] == sorted(digest, reverse=True)
assert page('articles', **{'filter[title][eq]': 'Research digest', 'count': 'true'})['meta']['pagination']['total'] == len(digest)
assert {r['id'] for r in walk('articles', **{'filter[id][in]': ['1', '2', '3']})[0]} == {1, 2, 3} & visible
empty = page('articles', **{'filter[title][eq]': 'No such title'})
assert empty['data'] == [] and empty['meta']['pagination'] == {**empty['meta']['pagination'], 'hasMore': False, 'nextCursor': None}

# Projection: only readable fields; default = all readable.
assert all(set(r) == {'id', 'title'} for r in page('articles')['data'])
assert all(set(r) == {'id', 'title', 'body', 'restricted'} for r in page('articles', editor)['data'])
assert all(set(r) == {'title'} for r in page('articles', fields='title')['data'])

# --- Hidden fields cannot be used indirectly.
for params in ({'fields': 'body'}, {'sort': 'body'}, {'filter[body][contains]': 'Bulk'},
               {'filter[restricted][eq]': 'true'}, {'fields': 'cover_version_id'}, {'expand': 'title'}):
    status = items('articles', **params)[0]
    assert status in (403, 422), (params, status)
expect(403, 'forbidden', items('articles', fields='body'))
expect(403, 'forbidden', items('articles', fields='cover_version_id'))  # unmapped looks identical to hidden
expect(404, 'not_found', items('authors'))  # enrolled? no -> same as unknown
expect(404, 'not_found', items('nonexistent'))
for bad in ({'limit': '0'}, {'limit': '101'}, {'unknown': 'x'}, {'filter[title][like]': 'x'},
            {'filter[id][gt]': 'abc'}, {'sort': 'id,id,id,id,id,id'}, {'search': 'x' * 201}):
    expect(422, 'validation_failed', items('articles', **bad))

# Search scans readable strings only: a word present only in a hidden body never matches anonymously.
sql("INSERT INTO reference.articles (title, body, author_id, restricted) VALUES ('Plain title', 'zebracorn secret', 1, false)")
assert page('articles', search='zebracorn')['data'] == []
assert [r['title'] for r in page('articles', editor, search='zebracorn')['data']] == ['Plain title']
assert len(page('articles', search='RESEARCH', count='true')['data']) > 0  # case-insensitive
assert page('articles', search='100%_\\')['data'] == []  # LIKE metacharacters are literal

# Detail: filtered-out and missing rows are indistinguishable.
restricted_id = min(everything - visible)
public_id = min(visible)
assert expect(200, None, call('GET', f'/api/v1/items/articles/{public_id}'))['data'] == {'id': public_id, 'title': sql(f'SELECT title FROM reference.articles WHERE id={public_id}')}
hidden = expect(404, 'not_found', call('GET', f'/api/v1/items/articles/{restricted_id}'))
missing = expect(404, 'not_found', call('GET', '/api/v1/items/articles/999999'))
assert hidden['error']['message'] == missing['error']['message']
expect(404, 'not_found', editor.get(f'/api/v1/items/articles/{restricted_id}'))
assert expect(200, None, publisher.get(f'/api/v1/items/articles/{restricted_id}'))['data']['restricted'] is True
expect(422, 'validation_failed', call('GET', '/api/v1/items/articles/not-a-number'))

# --- Cursors are bound to caller, collection and query; tampering is rejected.
first = page('articles', sort='title', limit=5)['meta']['pagination']['nextCursor']
raw = bytearray(first.encode())
raw[len(raw) // 2] ^= 1
expect(422, 'validation_failed', items('articles', sort='title', limit=5, cursor=raw.decode(errors='replace')))
expect(422, 'validation_failed', items('articles', sort='-title', limit=5, cursor=first))
expect(422, 'validation_failed', items('articles', editor, sort='title', limit=5, cursor=first))
expect(422, 'validation_failed', items('articles', search='notes', sort='title', limit=5, cursor=first))
assert page('articles', sort='title', limit=5, cursor=first)['data']

# --- NULLs and heavy ties in a sort column.
sql('CREATE TABLE reference.events (id integer PRIMARY KEY, rank integer, label text NOT NULL)')
sql("INSERT INTO reference.events SELECT n, CASE WHEN n % 4 = 0 THEN NULL ELSE n % 3 END, 'e' || n FROM generate_series(1, 37) n")
apply_json('schema', {'name': 'events', 'schema': 'reference', 'table': 'events', 'label': 'Events',
                      'fields': [{'name': 'id', 'label': 'ID'}, {'name': 'rank', 'label': 'Rank'}, {'name': 'label', 'label': 'Label'}]})
apply_json('policy', read_policy('anonymous', 'events', ['id', 'rank', 'label']))
for sort in ('rank', '-rank', 'rank,-label', '-rank,label'):
    rows, _ = walk('events', sort=sort, limit=5)
    assert sorted(r['id'] for r in rows) == list(range(1, 38)), sort
    ranks = [r['rank'] for r in rows]
    nulls = ranks.index(None)
    assert all(r is None for r in ranks[nulls:]), (sort, ranks)  # NULLs last in both directions
    present = ranks[:nulls]
    assert present == sorted(present, reverse=sort.startswith('-')), (sort, ranks)
assert page('events', **{'filter[rank][is_null]': 'true', 'count': 'true'})['meta']['pagination']['total'] == 9

# --- Relations never leak hidden targets.
sql('''CREATE TABLE reference.people (id integer PRIMARY KEY, name text NOT NULL, hidden boolean NOT NULL DEFAULT false);
       CREATE TABLE reference.posts (id integer PRIMARY KEY, title text NOT NULL, author_id integer REFERENCES reference.people);
       CREATE TABLE reference.post_reviewers (post_id integer REFERENCES reference.posts, person_id integer REFERENCES reference.people,
                                              PRIMARY KEY (post_id, person_id));
       INSERT INTO reference.people SELECT n, 'Person ' || n, n = 2 FROM generate_series(1, 30) n;
       INSERT INTO reference.posts VALUES (1, 'Visible author', 1), (2, 'Hidden author', 2), (3, 'Many reviewers', NULL);
       INSERT INTO reference.post_reviewers VALUES (1, 1), (1, 2);
       INSERT INTO reference.post_reviewers SELECT 3, n FROM generate_series(1, 30) n;''')
apply_json('schema', {'name': 'people', 'schema': 'reference', 'table': 'people', 'label': 'People',
                      'fields': [{'name': 'id', 'label': 'ID'}, {'name': 'name', 'label': 'Name'}, {'name': 'hidden', 'label': 'Hidden'}]})
apply_json('schema', {'name': 'posts', 'schema': 'reference', 'table': 'posts', 'label': 'Posts',
                      'fields': [{'name': 'id', 'label': 'ID'}, {'name': 'title', 'label': 'Title'}, {'name': 'author_id', 'label': 'Author'}],
                      'junctions': [{'name': 'reviewers', 'label': 'Reviewers', 'schema': 'reference', 'table': 'post_reviewers',
                                     'sourceColumn': 'post_id', 'targetColumn': 'person_id'}]})
apply_json('policy', read_policy('anonymous', 'people', ['id', 'name'], [{'field': 'hidden', 'op': 'eq', 'value': False}]))
apply_json('policy', read_policy('anonymous', 'posts', ['id', 'title', 'author_id', 'reviewers']))
posts = {r['id']: r for r in page('posts')['data']}
assert posts[1]['author_id'] == 1 and posts[2]['author_id'] is None  # hidden target id is never exposed
assert posts[1]['reviewers'] == {'items': [1], 'hasMore': False}
assert len(posts[3]['reviewers']['items']) == 20 and posts[3]['reviewers']['hasMore'] is True
assert 2 not in posts[3]['reviewers']['items']
expanded = {r['id']: r for r in page('posts', expand='author_id,reviewers')['data']}
assert expanded[1]['author_id'] == {'id': 1, 'name': 'Person 1'} and expanded[2]['author_id'] is None
assert expanded[1]['reviewers']['items'] == [{'id': 1, 'name': 'Person 1'}]
assert page('posts', **{'filter[author_id][eq]': '2'})['data'] == []
assert {r['id'] for r in page('posts', **{'filter[author_id][is_null]': 'true'})['data']} == {2, 3}
expect(422, 'validation_failed', items('posts', sort='author_id'))
expect(422, 'validation_failed', items('posts', **{'filter[reviewers][eq]': '1'}))
assert expect(200, None, call('GET', '/api/v1/items/posts/2?expand=author_id'))['data']['author_id'] is None
expect(404, 'not_found', call('GET', '/api/v1/items/people/2'))

# --- Exact numeric representation.
apply_json('schema', {'name': 'prices', 'schema': 'reference', 'table': 'prices', 'label': 'Prices',
                      'fields': [{'name': 'id', 'label': 'ID'}, {'name': 'amount', 'label': 'Amount'}]})
apply_json('policy', read_policy('anonymous', 'prices', ['id', 'amount']))
sql("INSERT INTO reference.prices (id, amount) VALUES (9007199254740993, 12345678901234567890.12345678)")
assert page('prices')['data'] == [{'id': '9007199254740993', 'amount': '12345678901234567890.12345678'}]
assert expect(200, None, call('GET', '/api/v1/items/prices/9007199254740993'))['data']['amount'] == '12345678901234567890.12345678'

# --- Per-caller OpenAPI describes exactly the readable collections and fields.
def readable_properties(spec, collection):
    for schema in spec['components']['schemas'].values():
        if schema.get('x-tsuzuri-collection') == collection:
            return set(schema.get('properties', {}))
    raise AssertionError(f'no item schema for {collection}')


anon_spec = openapi()
editor_spec = openapi(cookie=editor.cookie)
assert '/api/v1/items/articles' in anon_spec['paths'] and '/api/v1/items/articles/{id}' in anon_spec['paths']
assert '/api/v1/items/authors' not in anon_spec['paths']
assert readable_properties(anon_spec, 'articles') == {'id', 'title'}
assert readable_properties(editor_spec, 'articles') == {'id', 'title', 'body', 'restricted'}
tmp = Path(os.environ['TMPDIR_IDENTITY'])
(tmp / 'editor.openapi.json').write_text(json.dumps(editor_spec))
contracts = Path('contracts').resolve()
subprocess.run([contracts / 'node_modules/.bin/openapi-typescript', tmp / 'editor.openapi.json', '-o', tmp / 'live.d.ts'],
               check=True, capture_output=True)
(tmp / 'consumer.ts').write_text('''import type { paths } from "./live";
type Page = paths["/api/v1/items/articles"]["get"]["responses"][200]["content"]["application/json"];
export function titles(page: Page): (string | undefined)[] { return page.data.map((item) => item.title); }
export function bodies(page: Page): (string | undefined)[] { return page.data.map((item) => item.body); }
export function next(page: Page): string | null { return page.meta.pagination.nextCursor; }
''')
check = subprocess.run([contracts / 'node_modules/.bin/tsc', '--noEmit', '--strict', '--target', 'es2022',
                        '--moduleResolution', 'bundler', '--module', 'esnext', tmp / 'consumer.ts'],
                       capture_output=True, text=True)
assert check.returncode == 0, check.stdout + check.stderr

# --- Saved views: per user, validated against current grants, revalidated on read.
view_query = {'sort': ['-title'], 'search': 'digest', 'filters': [{'field': 'title', 'op': 'contains', 'values': ['digest']}]}
expect(401, 'unauthorized', call('POST', '/api/v1/views', {'collection': 'articles', 'name': 'Digest', 'query': view_query}))
expect(403, 'csrf_failed', editor.send('POST', '/api/v1/views', {'collection': 'articles', 'name': 'Digest', 'query': view_query}, csrf=False))
expect(422, 'validation_failed', editor.send('POST', '/api/v1/views', {'collection': 'articles', 'name': 'Bad', 'query': {'sort': ['cover_version_id']}}))
view = expect(200, None, editor.send('POST', '/api/v1/views', {'collection': 'articles', 'name': 'Digest', 'query': {**view_query, 'fields': ['id', 'title', 'body']}}))['data']
assert view['valid'] is True and view['collection'] == 'articles'
expect(409, 'conflict', editor.send('POST', '/api/v1/views', {'collection': 'articles', 'name': 'Digest', 'query': view_query}))
listed = expect(200, None, editor.get('/api/v1/views?collection=articles'))
assert [v['id'] for v in listed['data']] == [view['id']] and listed['meta']['pagination']['hasMore'] is False
assert expect(200, None, publisher.get('/api/v1/views?collection=articles'))['data'] == []
expect(404, 'not_found', publisher.send('DELETE', f"/api/v1/views/{view['id']}"))
narrow = read_policy('editor', 'articles', ['id', 'title', 'restricted'], [{'field': 'restricted', 'op': 'eq', 'value': False}])
apply_json('policy', narrow)  # body no longer readable: the stored view is reported, not rewritten
stale = expect(200, None, editor.get('/api/v1/views?collection=articles'))['data'][0]
assert stale['valid'] is False and stale['query']['fields'] == ['id', 'title', 'body']
cli('policy', 'apply', Path('db/fixtures/policies/editor.articles.json'))
assert expect(200, None, editor.get('/api/v1/views?collection=articles'))['data'][0]['valid'] is True
renamed = expect(200, None, editor.send('PUT', f"/api/v1/views/{view['id']}", {'name': 'Digests', 'query': view_query}))['data']
assert renamed['name'] == 'Digests' and renamed['updatedAt'] >= view['updatedAt']
expect(200, None, editor.send('DELETE', f"/api/v1/views/{view['id']}"))
assert expect(200, None, editor.get('/api/v1/views?collection=articles'))['data'] == []

# --- Removing access revokes the runtime grant and the API path immediately.
cli('policy', 'remove', 'anonymous', 'events')
expect(404, 'not_found', items('events'))
cli('schema', 'remove', 'events')
sql('SELECT label FROM reference.events LIMIT 1', database=runtime_url, succeeds=False)

# Leave only the articles fixture for the Studio E2E.
for name in ('posts', 'people', 'prices'):
    cli('policy', 'remove', 'anonymous', name)
    cli('schema', 'remove', name)
print('PASS: column grants, keyset pagination with ties/NULLs, counts, hidden-field isolation, search, detail parity, cursor binding, relation visibility, exact numerics, per-caller OpenAPI client')
