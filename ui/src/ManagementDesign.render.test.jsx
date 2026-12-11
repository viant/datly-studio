import React from 'react';
import {test,expect,vi} from 'vitest';
import {render,screen,waitFor,within} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import ManagementWindowRuntime from './ManagementWindowRuntime.jsx';
import {managementResourceFixture} from './managementWindowFixture.js';
let sequence=0;
function mount(name,execute){
 const api={readManagementResource:async()=>managementResourceFixture(name),fetchMCPDataSource:vi.fn(execute),listMCPTools:async()=>[]};
 render(<ManagementWindowRuntime api={api} uri={`window://datastudio/${name}`} instanceKey={`design-${++sequence}`}/>);return api;
}
test('empty SQL workspace explains connector setup and its existing New SQL action stays disabled',async()=>{
 const api=mount('schema',async()=>({items:[]}));
 await screen.findByRole('heading',{name:'Connect a data source'});
 expect(screen.getByRole('heading',{name:'SQL Explorer'})).toBeTruthy();
 expect(screen.getByRole('button',{name:'New SQL',exact:true}).disabled).toBe(true);
 expect(screen.getByRole('button',{name:'Edit lookup lists',exact:true}).disabled).toBe(true);
 expect(screen.queryByRole('button',{name:'Load schemas'})).toBeNull();
 expect(screen.queryByRole('heading',{name:'No matching tables'})).toBeNull();
 expect(api.fetchMCPDataSource.mock.calls.every(([source])=>source.backend.method==='studio.sdk.connectors.list')).toBe(true);
});
test('SQL shows search guidance until a real search and distinguishes an empty result',async()=>{
 const user=userEvent.setup();const api=mount('schema',async source=>source.backend.method==='studio.sdk.connectors.list'?{items:[{name:'warehouse',driver:'sqlite'}]}:{items:[]});
 await screen.findByText('Choose a project and schema, then search for tables or views.');
 expect(screen.queryByRole('heading',{name:'No matching tables'})).toBeNull();
 await user.click(screen.getByRole('button',{name:'Search tables',exact:true}));
 await screen.findByRole('heading',{name:'No matching tables'});
 expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.connectors.tables')[1]).toMatchObject({name:'warehouse',input:{query:'',offset:0}});
});
test('connector configuration starts with connection fields and existing advanced disclosures',async()=>{
 const user=userEvent.setup();mount('connectors',async source=>source.backend.method==='studio.sdk.namespaces.list'?{items:[]}:{items:[]});
 await user.click(await screen.findByRole('button',{name:'New connector',exact:true}));
 const dialog=await screen.findByRole('dialog',{name:'Connector configuration'});
 expect(within(dialog).getByLabelText('Name',{exact:true})).toBeTruthy();
 expect(within(dialog).queryByRole('alert')).toBeNull();
 expect(within(dialog).queryByLabelText('Outcome')).toBeNull();expect(within(dialog).queryByPlaceholderText('Search…')).toBeNull();
 for(const name of ['Replace or remove a secret','Projects and schemas','Advanced configuration'])expect(within(dialog).getByRole('button',{name:'Expand '+name}).getAttribute('aria-expanded')).toBe('false');
 expect(within(dialog).queryByRole('button',{name:'Reload saved revision'})).toBeNull();
 await user.click(within(dialog).getByRole('button',{name:'Expand Advanced configuration'}));
 expect(within(dialog).getByRole('button',{name:'Apply YAML'})).toBeTruthy();
 const save=within(dialog).getByRole('button',{name:'Save',exact:true});expect(save.classList.contains('bp6-intent-primary')).toBe(true);
 await user.click(within(dialog).getByRole('button',{name:'Cancel',exact:true}));
 await waitFor(()=>expect(screen.queryByRole('dialog')).toBeNull());
});
test('audit access restriction is distinct from an empty inventory and does not fetch events',async()=>{
 const api=mount('audit',async source=>source.backend.method==='studio.sdk.audit.status'?{enabled:true,canView:false,canManage:true,viewerRole:'AUDIT_VIEWER'}:{items:[]});
 await screen.findByText('Reading audit events requires the AUDIT_VIEWER role.');
 expect(screen.queryByRole('button',{name:'Export CSV'})).toBeNull();
 expect(screen.queryByLabelText('Tool name')).toBeNull();
 expect(screen.queryByRole('heading',{name:'No audit events'})).toBeNull();
 expect(screen.getByRole('button',{name:'Expand Audit capture settings'})).toBeTruthy();
 expect(api.fetchMCPDataSource.mock.calls.every(([source])=>source.backend.method==='studio.sdk.audit.status')).toBe(true);
});
test('runtime shows independent host, generation and count facts',async()=>{
 mount('runtime',async()=>({status:'idle',activeGeneration:null,reportCount:0,host:{status:'ready',revision:1}}));
 await screen.findByText('Host readiness');await screen.findByText('Ready · runtime revision 1');
 expect(screen.getByText('Active generation')).toBeTruthy();expect(screen.getByText('No active generation')).toBeTruthy();
 expect(screen.getByText('Deployed components')).toBeTruthy();expect(screen.getByText('0',{exact:true})).toBeTruthy();
 expect(screen.queryByText(/idle record/)).toBeNull();
 for(const name of ['Components','MCP tools','Resources'])expect(screen.getByRole('tab',{name,exact:true})).toBeTruthy();
});
