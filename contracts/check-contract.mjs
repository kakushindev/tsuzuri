import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import Ajv2020 from 'ajv/dist/2020.js';

// Operate on the actual bundled 3.1 schemas, not a second TypeScript model.
const ajv = new Ajv2020({ strict: false, validateFormats: false, allErrors: true });
const keys = ['data', 'error', 'meta'];
const validators = new Map();
const examples = new Map();
const verbs = new Set(['get', 'post', 'put', 'patch', 'delete', 'options', 'head', 'trace']);
const parts = (schema) => [schema, ...(schema.allOf ?? []).flatMap(parts)];

const specs = {};
// live.json is the implemented contract served (filtered) by the API; it obeys the same envelope rules.
for (const name of ['fixed', 'articles', 'live']) {
  const spec = JSON.parse(readFileSync(new URL(`generated/${name}.json`, import.meta.url)));
  specs[name] = spec;
  assert.match(spec.openapi, /^3\.1\./);
  for (const pathItem of Object.values(spec.paths)) {
    for (const [method, operation] of Object.entries(pathItem)) {
      if (!verbs.has(method)) continue;
      const id = operation.operationId;
      for (const [status, response] of Object.entries(operation.responses)) {
        const label = `${name === 'live' ? 'live/' : ''}${id}:${status}`;
        // The CDN/file server is a byte delivery plane, not a CMS JSON endpoint.
        if (id === 'readPublishedAsset' || method === 'head' || status === '304') continue;
        assert.equal(response.headers?.['X-Request-ID']?.required, true, `${label}: missing request ID header`);
        if ((id === 'getOpenApi' || id === 'previewAsset') && status === '200') continue;
        assert.notEqual(status, '204', `${label}: use a 200 void envelope`);
        const json = response.content?.['application/json'];
        assert.ok(json?.schema, `${label}: expected JSON`);
        const schemas = parts(json.schema);
        const base = schemas.find((s) => s.additionalProperties === false && s.properties?.meta);
        assert.ok(base, `${label}: missing closed envelope`);
        assert.deepEqual([...base.required].sort(), keys, label);
        assert.deepEqual(Object.keys(base.properties).sort(), keys, label);
        const { meta, error, data } = base.properties;
        const isPage = Number(status) < 300 && (operation.parameters ?? []).some((p) => p.name === 'cursor');
        assert.deepEqual([...meta.required].sort(), isPage ? ['pagination', 'requestId'] : ['requestId'], label);
        assert.deepEqual(Object.keys(meta.properties).sort(), [...meta.required].sort(), label);
        assert.equal(meta.additionalProperties, false, label);
        assert.equal(meta.properties.requestId.type, 'string', label);
        if (Number(status) < 300) {
          assert.equal(error.type, 'null', label);
          const payload = (schemas.find((s) => s !== base && s.properties?.data) ?? base).properties.data;
          assert.ok(payload && Object.keys(payload).length, `${label}: untyped success data`);
          assert.equal(payload.type === 'array', isPage, `${label}: page/data mismatch`);
        } else {
          assert.equal(data.type, 'null', label);
          assert.deepEqual([...error.required].sort(), ['code', 'message'], label);
          assert.equal(error.properties.code.type, 'string', label);
          assert.equal(error.properties.message.type, 'string', label);
          assert.equal(error.properties.details.type, 'object', label);
        }
        const validate = ajv.compile(json.schema);
        validators.set(label, validate);
        const declared = json.examples ? Object.entries(json.examples).map(([key, item]) => [key, item.value]) : [];
        if (json.example !== undefined) declared.push(['default', json.example]);
        for (const [key, sample] of declared) {
          assert.ok(validate(sample), `${label}/${key}: ${ajv.errorsText(validate.errors)}`);
          examples.set(`${label}/${key}`, sample);
        }
      }
    }
  }
}

// Reference exchanges, not runtime traffic. Bind independent HTTP request IDs to bodies.
function assertExchange(label, requestIdHeader, value) {
  const validate = validators.get(label);
  assert.ok(validate?.(value), `${label}: ${ajv.errorsText(validate?.errors)}`);
  assert.equal(value.meta.requestId, requestIdHeader, `${label}: X-Request-ID differs from meta.requestId`);
}
const list = 'listPublishedArticles:200';
const first = examples.get(`${list}/firstPublisherPage`);
const last = examples.get(`${list}/lastAnonymousPage`);
const empty = examples.get(`${list}/emptyFilteredPage`);
assertExchange(list, 'req-p1', first);
assertExchange(list, 'req-a1', last);
assertExchange(list, 'req-a2', empty);
assert.equal(first.meta.pagination.total, 2); // both seeded live rows are visible to the publisher
assert.equal(last.meta.pagination.total, 1);  // restricted live row is invisible to anonymous
assert.deepEqual(empty.data, []);
assert.ok(!('total' in empty.meta.pagination));
assert.throws(() => assertExchange(list, 'wrong-id', first));
for (const mutate of [
  (p) => { delete p.meta.pagination; },
  (p) => { p.meta.pagination.hasMore = false; },
  (p) => { p.meta.pagination.nextCursor = null; },
  (p) => { p.meta.pagination.limit = 0; },
  (p) => { p.meta.pagination.total = -1; },
  (p) => { p.nextCursor = 'wrong-level'; },
  (p) => { p.error = { code: 'unexpected', message: 'bad success' }; },
]) {
  const malformed = structuredClone(first);
  mutate(malformed);
  assert.equal(validators.get(list)(malformed), false);
}
for (const [status, requestId, detail] of [['422', 'req-16', 'fields'], ['409', 'req-d2', 'current']]) {
  const label = `saveArticleDraft:${status}`;
  const failure = examples.get(`${label}/default`);
  assertExchange(label, requestId, failure);
  assert.ok(failure.error.details[detail]);
  for (const malformed of [
    { ...failure, data: {} },
    { ...failure, error: null },
    { ...failure, error: { ...failure.error, details: {} } },
    { ...failure, meta: { ...failure.meta, pagination: empty.meta.pagination } },
  ]) assert.equal(validators.get(label)(malformed), false);
}
assertExchange('logout:200', 'req-12', examples.get('logout:200/default'));

// Every implemented operation is part of the reference design with the same identity and statuses.
for (const [path, item] of Object.entries(specs.live.paths)) {
  for (const [method, operation] of Object.entries(item)) {
    if (!verbs.has(method)) continue;
    const reference = specs.fixed.paths[path]?.[method];
    assert.equal(reference?.operationId, operation.operationId, `live ${method} ${path} is not in fixed.yaml`);
    assert.deepEqual(Object.keys(operation.responses).sort(), Object.keys(reference.responses).sort(), `${operation.operationId}: status set differs`);
  }
}
// A session gets its CSRF token back from GET /session; a read token never does. Both validate in either document.
for (const prefix of ['', 'live/']) {
  const label = `${prefix}getIdentity:200`;
  const session = examples.get('getIdentity:200/session');
  const token = examples.get('getIdentity:200/readToken');
  assertExchange(label, 'req-s1', session);
  assertExchange(label, 'req-s2', token);
  const { email, ...withoutEmail } = session.data.identity;
  assert.equal(validators.get(label)({ ...session, data: { ...session.data, identity: withoutEmail } }), false);
  assert.equal(validators.get(label)({ ...session, data: session.data.identity }), false);
}
for (const prefix of ['', 'live/']) {
  const label = `${prefix}listTokens:200`;
  const page = examples.get('listTokens:200/lastPage');
  assertExchange(label, 'req-t1', page);
  const malformed = structuredClone(page);
  delete malformed.meta.pagination;
  assert.equal(validators.get(label)(malformed), false);
  assert.equal(validators.get(label)({ ...page, data: [{ ...page.data[0], secret: 'tsz_leak' }] }), false);
}
// Item pages type their pagination (total only when counted); saved views always state validity.
for (const prefix of ['', 'live/']) {
  const items = `${prefix}listItems:200`;
  const page = examples.get('listItems:200/countedPage');
  assertExchange(items, 'req-i1', page);
  for (const mutate of [
    (p) => { delete p.meta.pagination; },
    (p) => { p.meta.pagination.total = -1; },
    (p) => { p.meta.pagination.hasMore = false; },
    (p) => { p.data = p.data[0]; },
  ]) {
    const malformed = structuredClone(page);
    mutate(malformed);
    assert.equal(validators.get(items)(malformed), false);
  }
  const label = `${prefix}listViews:200`;
  const views = examples.get('listViews:200/withInvalid');
  assertExchange(label, 'req-v1', views);
  assert.ok(views.data.some((v) => v.valid === false));
  const { valid, ...withoutValid } = views.data[0];
  assert.equal(validators.get(label)({ ...views, data: [withoutValid] }), false);
  assert.equal(validators.get(label)({ ...views, data: [{ ...views.data[0], query: { sort: '-title' } }] }), false);
}
console.log(`Checked ${validators.size} JSON operation/status schemas and ${examples.size} examples.`);
