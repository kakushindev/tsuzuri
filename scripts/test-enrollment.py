"""Called by test-bootstrap.sh against its disposable database and running API.

Leaves exactly: enrollment `articles` plus the fixture policies for anonymous,
editor and publisher, which the identity matrix and Studio E2E depend on.
"""
import json
from pathlib import Path

from smoke import apply_json, call, cli, expect, read_policy, runtime_url, sql

fixture = Path('db/fixtures/articles.enrollment.json')
policies = Path('db/fixtures/policies')


def schema(status=200, bearer=None):
    result = call('GET', '/api/v1/schema', bearer=bearer)
    if status != 200:
        expect(status, None, result)
        assert result[1]['data'] is None and result[1]['error']['code']
        return
    payload = expect(200, None, result)
    return {c['name']: {f['name']: f for f in c['fields']} for c in payload['data']['collections']}


assert schema() == {}
schema(401, bearer='unrecognized')
assert json.loads(cli('schema', 'inspect', 'reference', 'articles'))['primaryKey'] == ['id']
assert not json.loads(cli('schema', 'inspect', 'reference', 'article_tags'))['supported']
cli('schema', 'apply', fixture, database=runtime_url, succeeds=False)
sql('SELECT title FROM reference.articles', database=runtime_url, succeeds=False)
first = json.loads(cli('schema', 'apply', fixture))

# Enrollment alone exposes nothing; a policy is the only grant.
assert schema() == {}
anonymous = policies / 'anonymous.articles.json'
cli('policy', 'apply', anonymous, database=runtime_url, succeeds=False)
cli('policy', 'apply', anonymous)
assert set(schema()['articles']) == {'id', 'title'}
assert not any(f['writable'] for f in schema()['articles'].values())
article = json.loads(fixture.read_text())
apply_json('policy', dict(read_policy('anonymous', 'articles', ['id', 'title']), write={'fields': ['title']}), succeeds=False)
apply_json('policy', read_policy('anonymous', 'articles', ['id', 'nonexistent']), succeeds=False)
apply_json('policy', read_policy('anonymous', 'articles', ['id'], [{'field': 'restricted', 'op': 'eq', 'value': 'no'}]), succeeds=False)
apply_json('schema', dict(article, fields=[{'name': 'nonexistent', 'label': 'Bad'}]), succeeds=False)
assert set(schema()['articles']) == {'id', 'title'}  # invalid changes keep the last good state
cli('policy', 'remove', 'anonymous', 'articles')
assert schema() == {}
cli('policy', 'apply', anonymous)

# Foreign keys and composite junctions need explicit enrollment AND a readable target identity.
for name in ('authors', 'tags'):
    apply_json('schema', dict(name=name, schema='reference', table=name, label=name.title(),
                              fields=[{'name': 'id', 'label': 'ID'}]))
relations = dict(article, fields=article['fields'] + [dict(name='author_id', label='Author')],
                 junctions=[dict(name='tags', label='Tags', schema='reference', table='article_tags',
                                 sourceColumn='article_id', targetColumn='tag_id')])
apply_json('schema', relations)
apply_json('policy', read_policy('anonymous', 'articles', ['id', 'title', 'author_id', 'tags'],
                                 [{'field': 'restricted', 'op': 'eq', 'value': False}]))
assert {'author_id', 'tags'}.isdisjoint(schema()['articles'])  # targets not readable yet
for name in ('authors', 'tags'):
    apply_json('policy', read_policy('anonymous', name, ['id']))
fields = schema()['articles']
assert fields['author_id']['targetCollection'] == 'authors'
assert fields['tags']['targetCollection'] == 'tags'
assert fields['tags']['widget'] == 'multi-relation'
cli('schema', 'remove', 'tags', succeeds=False)  # a policy still references it
cli('policy', 'remove', 'anonymous', 'tags')
assert 'tags' not in schema()['articles']
cli('schema', 'remove', 'tags')
cli('policy', 'remove', 'anonymous', 'authors')
cli('schema', 'remove', 'authors')
apply_json('schema', article, succeeds=False)  # refused: the policy still names author_id/tags
cli('policy', 'apply', anonymous)
cli('schema', 'apply', fixture)
assert set(schema()['articles']) == {'id', 'title'}

# A precision-sensitive type is a string in the studio, not a JS double.
sql('CREATE TABLE reference.prices (id bigint PRIMARY KEY, amount numeric(30,8), unsupported jsonpath)')
info = json.loads(cli('schema', 'inspect', 'reference', 'prices'))
columns = {c['name']: c for c in info['columns']}
assert columns['id']['type'] == 'bigint-string' and columns['amount']['type'] == 'decimal-string'
assert not columns['unsupported']['supported']

# Business DDL is external. A changed type must invalidate metadata, not alter the table back.
sql('ALTER TABLE reference.articles ALTER COLUMN title TYPE varchar(300)')
schema(503)
last = json.loads(cli('schema', 'apply', fixture))
assert last['revision'] > first['revision']
assert set(schema()) == {'articles'} and set(schema()['articles']) == {'id', 'title'}
assert sql("SELECT format_type(atttypid,atttypmod) FROM pg_attribute WHERE attrelid='reference.articles'::regclass AND attname='title'") == 'character varying(300)'
assert sql('SELECT count(*) FROM cms.enrollment_audit') != '0'
assert sql('SELECT count(*) FROM cms.policy_audit') != '0'

for role in ('editor', 'publisher'):
    cli('policy', 'apply', policies / f'{role}.articles.json')
listed = json.loads(cli('policy', 'list'))
assert len(listed) == 3, listed
print('PASS: operator grants, enrollment ≠ exposure, policy validation, explicit relations, type fidelity and drift/revalidation')
