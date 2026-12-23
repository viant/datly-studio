const { createRequire } = require('module'),
  fs = require('fs'),
  path = require('path'),
  assert = require('assert/strict');
// TestDirectComponentReleaseBrowser starts a private synthetic listener. Its
// signed test session is received over stdin and never given to the page.
const root = process.cwd();
const r = createRequire(root + '/package.json');
const forge = process.env.FORGE_SOURCE_ROOT
  ? path.resolve(process.env.FORGE_SOURCE_ROOT)
  : path.join(root, 'node_modules/forge');
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
const url = new URL('http://' + input.address);
assert.equal(url.hostname, '127.0.0.1');
assert.ok(url.port && !url.username && !url.password);
const contents = r('yaml').parse(
  fs.readFileSync('../internal/managementcatalog/windows/reader-workbench/shared/main.yaml', 'utf8')
);
const workbench = contents.window.view.content.readerWorkbench;
const dataSource = contents.dataSources;
const code = `
import React from 'react'
import {createRoot} from 'react-dom/client'
import '@blueprintjs/core/lib/css/blueprint.css'
import ReleaseRevision,{componentReleaseAPI} from 'forge/release-manager/revision'
import {createWorkbenchAPI} from 'forge/reader-workbench/models/apiBindings'
import {managementWindowTransport} from './src/managementWindow.js'
let i=1
// The synthetic named policy heads come from the fixture. All release operations go over HTTP.
const host={
 async callReleaseTool(name,args){
  const r=await fetch('/forge/mcp',{method:'POST',headers:{'Content-Type':'application/json','Accept':'application/json, text/event-stream','Mcp-Method':'tools/call','Mcp-Name':name,'Mcp-Protocol-Version':'2026-07-28'},body:JSON.stringify({jsonrpc:'2.0',id:i++,method:'tools/call',params:{name,arguments:args,_meta:{'io.modelcontextprotocol/protocolVersion':'2026-07-28','io.modelcontextprotocol/clientCapabilities':{}}}})})
  const text=await r.text()
  if(!r.ok)throw Error('HTTP '+r.status)
  const result=JSON.parse(text.trim().startsWith('{')?text:text.split('\\n').find(l=>l.startsWith('data:')).slice(5)).result
  if(!result||result.isError)throw Error(name+' rejected')
  return result.structuredContent
 },
 async invokeManagementTool(name,args){
  if(name==='authz.sdk.namedPolicies.manage'&&args.operation==='releaseChoices')return {policies:window.heads}
  throw Error('Unexpected method '+name)
 }
}
const transport=managementWindowTransport(host,{dataSource:window.dataSource})
const api=createWorkbenchAPI({Context:dataSourceRef=>({handlers:{dataSource:{fetchRecords:async({parameters})=>({rows:[await transport({dataSourceRef,options:{inputParameters:parameters}})]})}}})},window.workbench)
const release=componentReleaseAPI(api,'demo')
const root=createRoot(document.getElementById('root'))
root.render(<ReleaseRevision api={release} uri="component://demo/records" version={4} sourceRevision={4} namespace="demo" title="Records" onApplied={v=>{window.outcome=v;root.unmount()}} onClose={()=>root.unmount()}/>)
`;
const bundle = r('esbuild').buildSync({
  stdin: { contents: code, resolveDir: root, loader: 'jsx' },
  alias: {
    'forge/resource-window/metadata': path.join(forge, 'src/runtime/resourceWindowMetadata.js'),
    'forge/release-manager/revision': path.join(forge, 'src/components/primitives/ReleaseRevision.jsx'),
    'forge/reader-workbench/models/apiBindings': path.join(
      forge,
      'src/components/readerWorkbench/apiBindings.js'
    ),
    react: path.join(root, 'node_modules/react'),
    'react-dom': path.join(root, 'node_modules/react-dom'),
    '@blueprintjs/core': path.join(root, 'node_modules/@blueprintjs/core'),
  },
  bundle: true,
  write: false,
  outfile: 'preview.js',
  loader: {
    '.woff2': 'dataurl',
    '.woff': 'dataurl',
    '.ttf': 'dataurl',
    '.svg': 'dataurl',
    '.eot': 'dataurl',
    '.js': 'jsx',
  },
  define: { 'process.env.NODE_ENV': '"production"' },
  minify: true,
  logLevel: 'error',
});
(async () => {
  const browser = await r('playwright').chromium.launch({
    channel: process.env.PLAYWRIGHT_CHANNEL || 'chrome',
    headless: true,
  });
  try {
    const page = await browser.newPage({ viewport: { width: 1100, height: 870 } });
    page.setDefaultTimeout(7500);
    const events = [];
    page.on('pageerror', (err) => console.log('browser error', err.message.slice(0, 200)));
    await page.route('**/*', async (route) => {
      const u = new URL(route.request().url());
      if (u.origin !== 'https://studio.example.com') return route.abort();
      if (u.pathname === '/fixture')
        return route.fulfill({ contentType: 'text/html', body: '<div id="root"></div>' });
      if (u.pathname !== '/forge/mcp') return route.abort();
      const method = route.request().headers()['mcp-name'];
      const name = route.request().postDataJSON().params.arguments.name;
      events.push(method === 'releases/list' && name ? method + '/' + name : method);
      const response = await route.fetch({
        url: new URL('/forge/mcp', url).href,
        headers: { ...route.request().headers(), Authorization: 'Bearer ' + input.token },
        maxRedirects: 0,
      });

      return route.fulfill({ response });
    });
    await page.goto('https://studio.example.com/fixture');
    await page.evaluate(
      ({ workbench, dataSource, heads }) => {
        Object.assign(window, { workbench, dataSource, heads });
      },
      { workbench, dataSource, heads: input.heads }
    );
    for (const file of bundle.outputFiles)
      if (file.path.endsWith('.css')) await page.addStyleTag({ content: file.text });
    await page.addScriptTag({ content: bundle.outputFiles.find((f) => f.path.endsWith('.js')).text });
    try {
      const pick = page.getByRole('radio', { name: /^Release/ });
      await pick.check();
      await page.getByRole('combobox').selectOption('production');
      await page.getByText(/Replaces v1/).waitFor();
      await page.getByText(/inactive and keep its audience/).waitFor();
      for (const width of [390, 1100]) {
        await page.setViewportSize({ width, height: 870 });
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width);
        if (process.env.RELEASE_SCREENSHOTS) {
          await page.screenshot({
            path: path.join(process.env.RELEASE_SCREENSHOTS, 'promotion' + width + '.png'),
            animations: 'disabled',
          });
        }
      }

      await page.getByRole('button', { name: 'Assign revision' }).click();
      await page.waitForFunction(() => !!window.outcome);
      const selected = await page.evaluate(() => window.outcome);
      assert.deepEqual(selected, { version: 4, audience: 'production' });
      assert.deepEqual(
        events.filter((e) => e.startsWith('releases/list')),
        ['releases/list', 'releases/list/production', 'releases/list/draft']
      );
      assert.equal(events.filter((e) => e === 'releases/publish').length, 2);
      console.log('Component v4 promoted via ' + events.join(' -> '));
    } catch (e) {
      throw e;
    }
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e.message.slice(0, 220));
  process.exitCode = 1;
});
