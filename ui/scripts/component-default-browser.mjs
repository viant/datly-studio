import assert from 'node:assert/strict';
import {mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import path from 'node:path';
import {DatabaseSync} from 'node:sqlite';
import {chromium} from 'playwright';

const origin = process.env.STUDIO_WORKBENCH_FIXTURE_URL;
assert.ok(origin, 'Set STUDIO_WORKBENCH_FIXTURE_URL to an owned, disposable Studio fixture');
const browser = await chromium.launch({channel: process.env.PLAYWRIGHT_CHANNEL || 'chrome'});
const dir = await mkdtemp(path.join(tmpdir(), 'studio-default-picker-'));
try {
  const context = await browser.newContext();
  const health = await (await context.request.get(origin + '/health')).json();
  assert.equal(health.status, 'ready');
  assert.ok(health.predicatePackage);
  const post = async (operation, data, namespaceId) => {
    const response = await context.request.post(origin + '/v1/studio/sdk/' + operation, {
      headers: namespaceId ? {'X-Studio-Namespace': namespaceId} : {}, data
    });
    const result = await response.json();
    assert.ok(response.ok(), operation + ' ' + JSON.stringify(result));
    return result;
  };
  const suffix = Date.now().toString(36);
  const name = 'my_db_' + suffix;
  const ns = await post('namespaces.create', {name:'east.' + suffix, title:'East ' + suffix});
  const source = path.join(dir, 'east.db');
  const db = new DatabaseSync(source);
  db.exec("CREATE TABLE markers(id INTEGER PRIMARY KEY, name TEXT); INSERT INTO markers VALUES(1,'east-marker')");
  db.close();
  const binding = {scopeId:ns.namespaceId, name};
  await post('connectors.create', {...binding, driver:'sqlite', dsnTemplate:source});
  await post('connectors.test', binding);
  const tested = await post('connectors.get', binding);
  await post('connectors.activate', {...binding, etag:tested.etag});

  const page = await context.newPage();
  const calls = [];
  page.on('request', req => {
    if (req.method() !== 'POST') return;
    const body = req.postDataJSON();
    if (body?.method === 'tools/call') calls.push(body.params);
  });
  await page.goto(origin + '/?section=components');
  await page.getByRole('combobox', {name:'Current namespace'}).selectOption(ns.namespaceId);
  await page.getByRole('button', {name:'New component', exact:true}).click();
  const dialog = page.getByRole('dialog', {name:'New component'});
  const title = 'East default ' + suffix;
  await dialog.getByLabel('Component title', {exact:true}).fill(title);
  await dialog.getByRole('button', {name:'Active connector'}).click();
  await page.getByRole('menuitem', {name:name + ' · sqlite', exact:true}).click();
  await dialog.getByRole('button', {name:'Create component', exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  assert.ok(calls.some(c=>c.name==='studio.sdk.connectors.list' && c.arguments.effectiveForNamespaceId===ns.namespaceId));
  assert.ok(calls.some(c=>c.name==='studio.sdk.components.create' && c.arguments.defaultConnectorName===name));
  const matches = await post('components.list', {query:title}, ns.namespaceId);
  assert.equal(matches.items.length, 1);
  const report = await post('components.get', {id:matches.items[0].id}, ns.namespaceId);
  assert.equal(report.defaultConnectorName, name);
  const dql = `#package('${report.componentScope}')
#setting($_ = $route('/markers','GET'))
#define($_ = $Rows<[]*Marker>(output/view))
SELECT markers.*, type(markers,'Marker') FROM (SELECT id,name FROM markers) markers`;
  const version = await post('versions.create', {reportId:report.id, input:{authoringMode:'dql',authoredDql:dql}}, ns.namespaceId);
  const result = await post('preview.execute', {reportId:report.id, versionNo:version.versionNo}, ns.namespaceId);
  assert.match(JSON.stringify(result.data), /east-marker/);
  console.log('Chrome created a component with the namespace-local default via MCP; public preview returned east-marker.');
} finally {
  await browser.close();
  await rm(dir, {recursive:true,force:true});
}
