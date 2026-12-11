import React from 'react';
import {test,expect,vi} from 'vitest';
import {render,screen,waitFor} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {ForgeThemeProvider} from 'forge/theme';
import ManagementWindowRuntime from './ManagementWindowRuntime.jsx';
import {managementResourceFixture} from './managementWindowFixture.js';

// Independent synthetic records; no datastore, account or access grants are used.
const namespaces=[
 {namespaceId:'a'.repeat(64),name:'alpha',title:'Alpha workspace',status:'active',visibility:'private',canManage:false},
 {namespaceId:'b'.repeat(64),name:'beta',title:'Beta workspace',status:'active',visibility:'private',canManage:false},
];
let serial=0;
function mount({themeId='baseline',mode='light',onComplete,rows=namespaces,currentNamespace={name:'beta'}}={}) {
 const api={readManagementResource:async()=>managementResourceFixture('namespaces'),fetchMCPDataSource:vi.fn(async source=>{
  if(source.backend.method==='studio.sdk.namespaces.list')return {canCreate:false,items:rows};
  if(source.backend.method==='studio.sdk.namespaces.permissions')return {canCreate:false};
  throw new Error('Selection must not write a record: '+source.backend.method);
 })};
 render(<ForgeThemeProvider themeId={themeId} mode={mode} componentSystem="shared"><ManagementWindowRuntime api={api} uri="window://datastudio/namespaces" instanceKey={'namespace-selection-'+(++serial)} parameters={{currentNamespace}} onComplete={onComplete}/></ForgeThemeProvider>);
 return api;
}
const selected=()=>[...document.querySelectorAll('tr.selected-row')].map(row=>row.textContent).join(' ');
test.each([['baseline','light'],['design-system-2','dark'],['example-theme','dark']])('namespace activation uses the native host result in %s %s',async(themeId,mode)=>{
 const user=userEvent.setup(),onComplete=vi.fn(()=>true),api=mount({themeId,mode,onComplete});
 await screen.findByRole('button',{name:'Beta workspace',exact:true});
 await waitFor(()=>expect(selected()).toContain('Beta workspace'));
 expect(onComplete).not.toHaveBeenCalled();
 await user.click(screen.getByRole('cell',{name:'alpha',exact:true}));
 await waitFor(()=>expect(onComplete).toHaveBeenCalledTimes(1));
 expect(onComplete.mock.calls[0][0]).toMatchObject({name:'alpha'});
 await waitFor(()=>expect(selected()).toContain('Alpha workspace'));
 screen.getByRole('button',{name:'Beta workspace',exact:true}).focus();await user.keyboard('{Enter}');
 await waitFor(()=>expect(onComplete).toHaveBeenCalledTimes(2));
 expect(onComplete.mock.calls[1][0]).toMatchObject({name:'beta'});
 await waitFor(()=>expect(selected()).toContain('Beta workspace'));
 expect(api.fetchMCPDataSource.mock.calls.every(([source])=>['studio.sdk.namespaces.list','studio.sdk.namespaces.permissions'].includes(source.backend.method))).toBe(true);
});
test('a canceled host completion retains the current namespace row',async()=>{
 const user=userEvent.setup(),onComplete=vi.fn(()=>false);mount({onComplete});
 await screen.findByRole('button',{name:'Beta workspace',exact:true});await waitFor(()=>expect(selected()).toContain('Beta workspace'));
 await user.click(screen.getByRole('cell',{name:'alpha',exact:true}));await waitFor(()=>expect(onComplete).toHaveBeenCalledTimes(1));
 expect(selected()).toContain('Beta workspace');
});
test('a standalone or settings consumer without completion keeps native selection and server capabilities',async()=>{
 const user=userEvent.setup(),api=mount();
 await screen.findByRole('button',{name:'Beta workspace',exact:true});await waitFor(()=>expect(selected()).toContain('Beta workspace'));
 await user.click(screen.getByRole('button',{name:'Alpha workspace',exact:true}));await waitFor(()=>expect(selected()).toContain('Alpha workspace'));
 expect(screen.getByRole('button',{name:'New namespace',exact:true}).disabled).toBe(true);
 expect(api.fetchMCPDataSource.mock.calls.every(([source])=>['studio.sdk.namespaces.list','studio.sdk.namespaces.permissions'].includes(source.backend.method))).toBe(true);
});

const sameNameRows=[
 {...namespaces[0],name:'shared',title:'First owner workspace',ownerId:'first-owner'},
 {...namespaces[1],name:'shared',title:'Second owner workspace',ownerId:'second-owner'},
];
test('canonical namespace identity selects the matching owner even when names are equal',async()=>{
 const user=userEvent.setup(),onComplete=vi.fn(()=>true);
 mount({rows:sameNameRows,currentNamespace:sameNameRows[1],onComplete});
 await screen.findByRole('button',{name:'Second owner workspace',exact:true});
 await waitFor(()=>expect(selected()).toContain('Second owner workspace'));
 expect(selected()).not.toContain('First owner workspace');
 await user.click(screen.getByRole('button',{name:'First owner workspace',exact:true}));
 await waitFor(()=>expect(onComplete).toHaveBeenCalledTimes(1));
 expect(onComplete.mock.calls[0][0].namespaceId).toBe(sameNameRows[0].namespaceId);
 await waitFor(()=>expect(selected()).toContain('First owner workspace'));
});
test.each([
 ['ambiguous name',{name:'shared'}],
 ['unavailable canonical identity',{namespaceId:'c'.repeat(64),name:'shared'}],
])('%s does not select a same-name neighbor',async(_label,currentNamespace)=>{
 const onComplete=vi.fn();mount({rows:sameNameRows,currentNamespace,onComplete});
 await screen.findByRole('button',{name:'Second owner workspace',exact:true});
 await waitFor(()=>expect(selected()).toBe(''));
 expect(onComplete).not.toHaveBeenCalled();
});
