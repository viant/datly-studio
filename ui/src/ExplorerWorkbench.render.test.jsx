import React from 'react';
import {test,expect,vi} from 'vitest';
import {act,render,screen,waitFor,within} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {EditorView} from '@codemirror/view';
import ManagementWindowRuntime from './ManagementWindowRuntime.jsx';
import {managementResourceFixture} from './managementWindowFixture.js';
let serial=0;
function mount({execute, namespace}={}) {
 const api={readManagementResource:async()=>managementResourceFixture('schema'),fetchMCPDataSource:vi.fn(async(source,input)=>{
  switch(source.backend.method){
   case 'studio.sdk.connectors.list':return {items:[{name:'Bq',driver:'bigquery',status:'active',scopeId:namespace?.namespaceId},{name:'other',driver:'sqlite',status:'active'}]};
   case 'studio.sdk.connectors.discover':return {catalog:'project',catalogs:[{name:'project'}],schemas:[{name:'dataset',catalog:'project'}]};
   case 'studio.sdk.connectors.tables':return {items:[{name:'orders',schema:'dataset',type:'TABLE'},{name:'customers',schema:'dataset',type:'TABLE'}]};
   case 'studio.sdk.connectors.table':return {table:{name:input.input.table,schema:'dataset'},columns:[{name:'id',type:'INTEGER'}]};
   case 'studio.sdk.connectors.test_sql':return execute?execute(input):{data:[{answer:input.input.sql}],duration:1,returnedRows:1,hasMore:false};
   case 'studio.sdk.components.create':return {id:'new-component',title:input.title,defaultConnectorName:input.defaultConnectorName};
   case 'studio.sdk.versions.create':return {versionNo:1,sourceRevision:1};
   case 'studio.sdk.versions.builder':return {applied:true};
   default:throw new Error('Unexpected '+source.backend.method);
  }
 })};const navigate=vi.fn();
 render(<ManagementWindowRuntime api={api} uri="window://datastudio/schema" parameters={{currentNamespace:namespace}} onNavigate={navigate} instanceKey={'explorer-tabs-'+(++serial)}/>);
 return {api,navigate};
}
async function editSQL(text){const element=await screen.findByRole('textbox',{name:'SQL query',exact:true});const view=EditorView.findFromDOM(element.closest('.cm-editor'));await act(async()=>view.dispatch({changes:{from:0,to:view.state.doc.length,insert:text}}));}

test('each execution gets an immutable result tab and sends the explicit uncapped timeout',async()=>{
 const user=userEvent.setup(),{api}=mount();await editSQL('SELECT 1 AS answer');
 const timeout=screen.getByLabelText('Timeout (seconds)',{exact:true});await user.clear(timeout);await user.type(timeout,'0');
 await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));
 await screen.findByText('SELECT 1 AS answer',{selector:'td'});
 const first=screen.getByRole('tab',{name:/Run 1/});
 await user.click(screen.getByRole('tab',{name:/SQL 1/}));await editSQL('SELECT 2 AS answer');
 await user.clear(screen.getByLabelText('Timeout (seconds)',{exact:true}));await user.type(screen.getByLabelText('Timeout (seconds)',{exact:true}),'600');
 await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));await screen.findByText('SELECT 2 AS answer',{selector:'td'});
 const calls=api.fetchMCPDataSource.mock.calls.filter(([source])=>source.backend.method==='studio.sdk.connectors.test_sql');
 expect(calls.map(([,input])=>input.input.timeoutSeconds)).toEqual([0,600]);
 await user.click(first);await user.click(screen.getByRole('button',{name:'Show SQL',exact:true}));expect(screen.getByRole('textbox',{name:'Executed SQL',exact:true}).textContent).toContain('SELECT 1 AS answer');
 expect(within(document.getElementById(first.getAttribute('aria-controls'))).getByLabelText('Timeout used (seconds)',{exact:true}).value).toBe('0');
 expect(screen.getAllByRole('tab').filter(tab=>tab.textContent.includes('Run '))).toHaveLength(2);
});

test('SQL tabs retain their connector and table discovery opens separate tabs',async()=>{
 const namespaceId='a'.repeat(64);
 const user=userEvent.setup(),{api}=mount({namespace:{namespaceId,canCreateConnector:true}});await editSQL('SELECT 1');
 const requests=operation=>api.fetchMCPDataSource.mock.calls.filter(([source])=>source.backend.method===operation).map(([,input])=>input);
 expect(requests('studio.sdk.connectors.list')).toEqual([expect.objectContaining({effectiveForNamespaceId:namespaceId})]);
 await user.click(screen.getByRole('button',{name:'Load schemas',exact:true}));
 await waitFor(()=>expect(requests('studio.sdk.connectors.discover')).toEqual([expect.objectContaining({name:'Bq',scopeId:namespaceId})]));
 await user.click(screen.getByRole('button',{name:'Connector',exact:true}));await user.click(await screen.findByRole('menuitem',{name:'other',exact:true}));
 await user.click(screen.getByRole('button',{name:'New SQL tab',exact:true}));await editSQL('SELECT 2');
 await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));await screen.findByText('SELECT 2',{selector:'td'});
 expect(requests('studio.sdk.connectors.test_sql').at(-1).name).toBe('other');
 expect(requests('studio.sdk.connectors.test_sql').at(-1)).not.toHaveProperty('scopeId');
 await user.click(screen.getByRole('tab',{name:/SQL 1.*Bq/}));
 await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));
 await screen.findByText('SELECT 1',{selector:'td'});
 expect(requests('studio.sdk.connectors.test_sql').at(-1)).toMatchObject({name:'Bq',scopeId:namespaceId});
 await user.click(screen.getByRole('button',{name:'Load schemas',exact:true}));await waitFor(()=>expect(screen.getByRole('button',{name:'Load schemas',exact:true}).disabled).toBe(false));
 await user.click(screen.getByRole('button',{name:'Search tables',exact:true}));
 const buttons=await screen.findAllByRole('button',{name:'Inspect table',exact:true});await user.click(buttons[0]);await screen.findByRole('tab',{name:/orders/});
 await user.click(screen.getAllByRole('button',{name:'Inspect table',exact:true})[1]);await screen.findByRole('tab',{name:/customers/});
 expect(screen.getByRole('tab',{name:/orders/})).toBeTruthy();expect(screen.getByRole('tab',{name:/SQL 1.*Bq/})).toBeTruthy();
});

test('a result tab validates the slug and creates a component from its original SQL and connector',async()=>{
 const user=userEvent.setup(),{api,navigate}=mount();await editSQL('SELECT 7 AS value');
 await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));await screen.findByText('SELECT 7 AS value',{selector:'td'});
 await user.click(screen.getByRole('button',{name:'Add as root view',exact:true}));
 const dialog=await screen.findByRole('dialog',{name:'Create component',exact:true});
 const slug=within(dialog).getByRole('textbox',{name:'Slug',exact:true});
 const create=within(dialog).getByRole('button',{name:'Create component',exact:true});
 await user.clear(slug);await user.type(slug,'aw_test');
 expect(slug.getAttribute('aria-invalid')).toBe('true');
 expect(within(dialog).getByRole('alert').textContent).toContain('use aw-test');
 await user.click(create);
 expect(api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.components.create')).toBe(false);
 await user.clear(slug);await user.type(slug,'aw-test');
 expect(slug.getAttribute('aria-invalid')).not.toBe('true');
 await user.click(create);
 await waitFor(()=>expect(navigate).toHaveBeenCalled());
 expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.components.create')[1]).toMatchObject({slug:'aw-test',defaultConnectorName:'Bq'});
 expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.versions.builder')[1].command.operation.reader.sql).toBe('SELECT 7 AS value');
});

test('overflowing tabs have clickable left and right scrolling controls',async()=>{
 const user=userEvent.setup();mount();await screen.findByRole('textbox',{name:'SQL query',exact:true});
 for(let index=0;index<5;index++)await user.click(screen.getByRole('button',{name:'New SQL tab',exact:true}));
 const rail=screen.getByRole('tablist',{name:'SQL and table tabs'});
 Object.defineProperties(rail,{scrollWidth:{configurable:true,value:1500},clientWidth:{configurable:true,value:300},scrollLeft:{configurable:true,writable:true,value:0}});
 rail.scrollBy=vi.fn(({left})=>{rail.scrollLeft=Math.max(0,Math.min(1200,rail.scrollLeft+left));rail.dispatchEvent(new Event('scroll'));});
 await act(async()=>rail.dispatchEvent(new Event('scroll')));
 expect(screen.getByRole('button',{name:'Scroll tabs left'}).disabled).toBe(true);
 await user.click(screen.getByRole('button',{name:'Scroll tabs right'}));
 await waitFor(()=>expect(screen.getByRole('button',{name:'Scroll tabs left'}).disabled).toBe(false));
 expect(rail.scrollLeft).toBeGreaterThan(0);
 await user.click(screen.getByRole('button',{name:'Scroll tabs left'}));
 await waitFor(()=>expect(rail.scrollLeft).toBe(0));
 expect(screen.getAllByRole('tab')).toHaveLength(6);
});


test('result tabs page on the server, cache previous pages and retain execution context',async()=>{
 const user=userEvent.setup(),{api}=mount({execute:input=>({data:[{marker:input.input.offset+1}],duration:1,offset:input.input.offset,limit:input.input.limit,returnedRows:input.input.limit,hasMore:input.input.offset===0})});
 await editSQL('SELECT id FROM records ORDER BY id');
 await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));
 await screen.findByText('1',{selector:'td'});
 expect(screen.queryByRole('textbox',{name:'Executed SQL',exact:true})).toBeNull();
 await user.click(screen.getByRole('button',{name:'Next',exact:true}));
 await screen.findByText('51',{selector:'td'});
 expect(screen.getByRole('button',{name:'Next',exact:true}).disabled).toBe(true);
 await user.click(screen.getByRole('button',{name:'Previous',exact:true}));
 await screen.findByText('1',{selector:'td'});
 await user.selectOptions(screen.getByLabelText('Rows per page'),'25');
 await screen.findByText('Page 1 · 25 rows');
 const calls=api.fetchMCPDataSource.mock.calls.filter(([source])=>source.backend.method==='studio.sdk.connectors.test_sql').map(([,input])=>input);
 expect(calls.map(input=>[input.input.offset,input.input.limit])).toEqual([[0,50],[50,50],[0,25]]);
 expect(calls.every(input=>input.name==='Bq'&&input.input.sql==='SELECT id FROM records ORDER BY id')).toBe(true);
 expect(screen.getAllByRole('tab').filter(tab=>tab.textContent.includes('Run '))).toHaveLength(1);
});

test.each([
 ['BigQuery','403','accessDenied','query','',"Access Denied: Table project.dataset.records: missing bigquery.tables.getData.\nJob reason: accessDenied"],
 ['MySQL','1146','','','42S02',"Table 'adlogs.missing_table' doesn't exist\nCheck schema ar_metadata."],
])('Explorer renders full %s native error and structured provider details',async(provider,code,reason,location,sqlState,message)=>{
 const user=userEvent.setup();
 mount({execute:()=>{throw Object.assign(new Error(message),{providerError:{provider,code,reason,location,sqlState,message}});}});
 await editSQL('SELECT advertiser_id FROM records');await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));
 const alert=await screen.findByRole('alert');
 expect(within(alert).getByLabelText('Database error message').textContent).toBe(message);
 const details=within(alert).getByLabelText('Database error details');expect(details.textContent).toContain(provider);expect(details.textContent).toContain(code);
 if(location)expect(details.textContent).toContain(location);if(sqlState)expect(details.textContent).toContain(sqlState);
 expect(alert.textContent).not.toContain('SQL test could not be compiled or executed');
});

test('Explorer renders provider text without interpreting markup and retains safe fallback',async()=>{
 const user=userEvent.setup();mount({execute:()=>{throw new Error('SQL test could not be compiled or executed. <img src=x onerror=alert(1)>');}});
 await editSQL('SELECT 1');await user.click(screen.getByRole('button',{name:'Run SQL',exact:true}));
 const alert=await screen.findByRole('alert');expect(alert.textContent).toContain('<img src=x onerror=alert(1)>');expect(alert.querySelector('img')).toBeNull();expect(within(alert).queryByLabelText('Database error details')).toBeNull();
});


test('table inspection disables prior SQL tab subview action until current metadata is ready',async()=>{
 const user=userEvent.setup(),{api}=mount();await screen.findByRole('textbox',{name:'SQL query',exact:true});
 await user.click(screen.getByRole('button',{name:'Load schemas',exact:true}));await waitFor(()=>expect(screen.getByRole('button',{name:'Load schemas',exact:true}).disabled).toBe(false));
 await user.click(screen.getByRole('button',{name:'Search tables',exact:true}));
 await user.click((await screen.findAllByRole('button',{name:'Inspect table',exact:true}))[0]);await screen.findByRole('tab',{name:/orders/});
 const prior=screen.getByRole('button',{name:'Add as subview',exact:true});expect(prior.disabled).toBe(false);
 const original=api.fetchMCPDataSource.getMockImplementation();let finish;
 api.fetchMCPDataSource.mockImplementation((source,input)=>{
  if(source.backend.method==='studio.sdk.connectors.table'&&input.input.table==='customers')return new Promise(resolve=>{finish=resolve;});
  if(source.backend.method==='studio.sdk.components.list')return Promise.resolve({items:[{id:'reader',title:'Reader',defaultConnectorName:'Bq'}]});
  if(source.backend.method==='studio.sdk.versions.list')return Promise.resolve({items:[{versionNo:1}]});
  if(source.backend.method==='studio.sdk.versions.inspect')return Promise.resolve({version:{versionNo:1,state:'draft',sourceRevision:1},capabilities:{canEdit:true},structure:{views:[{name:'orders'}]}});
  return original(source,input);
 });
 await user.click(screen.getAllByRole('button',{name:'Inspect table',exact:true})[1]);await waitFor(()=>expect(finish).toBeTypeOf('function'));
 expect(screen.getByRole('tab',{name:/orders/}).getAttribute('aria-selected')).toBe('true');
 expect(prior.disabled).toBe(true);
 // Root creation captures the existing tab and does not use the shared schema busy guard.
 const root=screen.getByRole('button',{name:'Add as root view',exact:true});expect(root.disabled).toBe(false);
 await user.click(root);const rootDialog=await screen.findByRole('dialog',{name:'Create component',exact:true});
 expect(within(rootDialog).getByLabelText('Component title',{exact:true}).value).toBe('Orders');
 await user.click(within(rootDialog).getByRole('button',{name:'Cancel',exact:true}));await waitFor(()=>expect(screen.queryByRole('dialog')).toBeNull());
 await user.click(prior);expect(api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.components.list')).toBe(false);
 await act(async()=>finish({table:{name:'customers',schema:'dataset'},columns:[{name:'id',type:'INTEGER'}]}));
 await screen.findByRole('tab',{name:/customers/});await waitFor(()=>expect(screen.getByRole('button',{name:'Add as subview',exact:true}).disabled).toBe(false));
 await user.click(screen.getByRole('button',{name:'Add as subview',exact:true}));
 await screen.findByRole('dialog');await waitFor(()=>expect(screen.getByLabelText('Child view identifier',{exact:true}).value).toBe('customers'));
 expect(api.fetchMCPDataSource.mock.calls.filter(([source])=>source.backend.method==='studio.sdk.components.list')).toHaveLength(1);
});
