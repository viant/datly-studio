import React from 'react';
import { describe, expect, test, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {managementResourceFixture} from './managementWindowFixture.js';
import { StudioApp } from './StudioApp.jsx';
import {readerWorkbenchDefaults} from './readerWorkbenchDefaults.js';
vi.mock('./ReleaseWorkspace.jsx',()=>({default:({namespace,scope='namespace'})=><section aria-label="Release manager fixture">Release {scope} {namespace}</section>}));

// Transform the lazy runtime as test setup, outside interaction deadlines.
import './ManagementWindowRuntime.jsx';

function catalogAPI() {
  const api = {
    readManagementResource: vi.fn(async(uri)=>managementResourceFixture(uri.split("/").at(-1))),
    listComponents: vi.fn().mockResolvedValue({ items: [] }),
    listNamespaces: vi.fn().mockResolvedValue({ items: [] }),
    getRuntimeStatus: vi.fn().mockResolvedValue({}),
    listConnectors: vi.fn(async (input = {}) => {
      if (input.query === 'missing' || input.status === 'disabled') return { items: [] };
      return { items: [{ name: 'reporting', driver: 'sqlite', status: 'active', ownerId: 'owner', lastTestStatus: 'passed', etag: 2 }] };
    }),
    disableConnector: vi.fn(),
  };
  api.invoke=vi.fn((operation,input)=>{
    if(operation==='namespaces.list')return api.listNamespaces(input);
    if(operation==='namespaces.delete')return api.deleteNamespace(input.name,input.etag);
    if(operation==='namespaces.get')return api.listNamespaces().then(page=>page.items.find(item=>item.name===input.name));
    if(operation==='connectors.list')return api.listConnectors(input);
    if(operation==='components.list')return api.listComponents(input);
    if(operation==='components.create')return api.createComponent(input);
    if(operation==='versions.list')return api.listVersions(input.reportId,input.input);
    if(operation==='runtime.status')return api.getRuntimeStatus();
    if(operation==='connectors.disable')return api.disableConnector(input.name,input.etag);
    throw new Error('Unexpected operation '+operation);
  });
  return api;
}

describe('Studio connector catalog', () => {
  test('transports host row scope metadata into the workbench and native builder command', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    const report = {id:'scoped-reader',title:'Scoped reader',slug:'scoped-reader',currentDraftVersion:2,status:'draft'};
    const version = {reportId:report.id,versionNo:2,sourceRevision:3,state:'draft',compileStatus:'valid'};
    const inspection = {version,capabilities:{canEdit:true,canRun:true,canPublish:true},diagnostics:[],
      structure:{component:{rootView:{name:'records',namespace:'record',source:{table:'main.records'},columns:[{name:'id',type:{name:'int'}}]},routes:[{path:'/records'}]},declarations:[]}};
    api.listComponents.mockResolvedValue({items:[report]});
    api.listVersions = vi.fn(async () => ({items:[version]}));
    const invoke = api.invoke;
    api.invoke = vi.fn((operation,input) => {
      if (operation === 'versions.inspect') return Promise.resolve(inspection);
      if (operation === 'versions.builder') return Promise.resolve({applied:true,inspection});
      return invoke(operation,input);
    });
    render(<StudioApp api={api} mode="development" subject="owner"/>);
    await user.click(screen.getByRole('button',{name:'Components',exact:true}));
    await screen.findByText('Scoped reader');
    await user.click(screen.getByRole('button',{name:'Open Reader Builder'}));
    await screen.findByRole('heading',{name:'Component graph'});
    await user.click(screen.getByRole('button',{name:'More actions'}));
    await user.click(await screen.findByRole('menuitem',{name:'Row access scope'}));
    expect(managementResourceFixture('reader-workbench').variants.default.window.view.content.readerWorkbench.defaults).toEqual(readerWorkbenchDefaults);
    await user.click(screen.getByRole('button',{name:'Bind entity scope'}));
    await waitFor(() => expect(api.invoke).toHaveBeenCalledWith('versions.builder',{
      reportId:report.id,versionNo:2,command:{expectedSourceRevision:3,operation:{type:'batch',operations:[
        {type:'addField',field:{name:'Auth',type:'*github.com/viant/datly-studio/runtime/accesscontext.Output',sourceKind:'component',sourceName:'GET:/_studio/access/context/scoped-reader/customer',required:true}},
        {type:'addField',field:{name:'AuthorizedEntityIDs',type:'[]string,[]int',sourceKind:'param',sourceName:'Auth.Scope.IDs',required:true,codec:{name:'EntityIDs'}}},
        {type:'addFieldPredicate',predicate:{name:'in',group:99,groupOperator:'AND',applyWhenAbsent:true,field:'AuthorizedEntityIDs',view:'record',args:['records','id']}},
      ]}},
    }));
  });
  test('opens the component catalog, inspects its saved reader, and returns to the catalog', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    const report = {id:'records',title:'Records reader',slug:'records',currentDraftVersion:2,status:'draft'};
    const version = {reportId:report.id,versionNo:2,sourceRevision:2,state:'draft',compileStatus:'valid'};
    api.listComponents.mockResolvedValue({items:[report]});
    api.listVersions = vi.fn(async () => ({items:[version]}));
    const invoke = api.invoke;
    api.invoke = vi.fn((operation,input) => {
      if (operation === 'versions.inspect') return Promise.resolve({
        version, capabilities:{canEdit:false,canRun:false,canPublish:false,canUseDql:false}, diagnostics:[],
        structure:{component:{rootView:{name:'records',source:{table:'records'},columns:[{name:'id',type:{name:'int'}}]},routes:[{path:'/records'}]}},
      });
      return invoke(operation,input);
    });
    render(<StudioApp api={api} mode="development" subject="owner"/>);
    await user.click(screen.getByRole('button',{name:'Components',exact:true}));
    await screen.findByText('Records reader');
    expect(api.readManagementResource).toHaveBeenCalledWith('window://datastudio/component-catalog');
    expect(api.readManagementResource).not.toHaveBeenCalledWith('window://datastudio/components');
    await user.click(screen.getByRole('button',{name:'Open Reader Builder'}));
    await screen.findByRole('main',{name:'Component editor'});
    await screen.findByRole('heading',{name:'Component graph'});
    expect(api.readManagementResource).toHaveBeenCalledWith('window://datastudio/reader-workbench');
    expect(api.invoke).toHaveBeenCalledWith('versions.inspect',expect.objectContaining({reportId:report.id,versionNo:2}));
    const back = () => within(screen.getByRole('main',{name:'Component editor'})).getByRole('button',{name:'Components',exact:true});
    await waitFor(() => expect(back().disabled).toBe(false));
    await user.click(back());
    await screen.findByRole('button',{name:'Open Reader Builder'});
    expect(screen.getByText('Records reader')).toBeTruthy();
    expect(api.readManagementResource).not.toHaveBeenCalledWith('window://datastudio/builder');
  });
  test('shows Releases only after all release tools are advertised for the selected namespace',async()=>{
    localStorage.clear();
    const api=catalogAPI();
    api.config={apiBaseURL:'http://release-ui.test'};
    api.setNamespace=vi.fn();api.setNamespaceBlocked=vi.fn();
    api.listNamespaces.mockResolvedValue({items:[{name:'sales',title:'Sales',ownerId:'owner',status:'active',namespaceId:'a'.repeat(64)}]});
    api.supportsReleases=vi.fn(async()=>false);
    render(<StudioApp api={api} mode="development" subject="owner"/>);
    await waitFor(()=>expect(api.supportsReleases).toHaveBeenCalledTimes(1));
    expect(api.supportsReleases).toHaveBeenCalledWith('sales');
    expect(screen.queryByRole('button',{name:'Namespace releases'})).toBeNull();
  });
  test('opens the namespace-bound release manager when release methods are advertised',async()=>{
    localStorage.clear();
    const api=catalogAPI();
    api.config={apiBaseURL:'http://release-ui.test'};
    api.setNamespace=vi.fn();api.setNamespaceBlocked=vi.fn();
    api.listNamespaces.mockResolvedValue({items:[{name:'sales',title:'Sales',ownerId:'owner',status:'active',namespaceId:'a'.repeat(64)}]});
    api.supportsReleases=vi.fn(async()=>true);
    const user=userEvent.setup();
    render(<StudioApp api={api} mode="development" subject="owner"/>);
    await user.click(await screen.findByRole('button',{name:'Namespace releases'}));
    expect(api.supportsReleases).toHaveBeenCalledWith('sales');
    expect(await screen.findByText('Release namespace sales')).toBeTruthy();
  });
  test('separates global releases from resources in the current namespace',async()=>{
    localStorage.clear();
    const api=catalogAPI();
    api.config={apiBaseURL:'http://global-release-ui.test'};
    api.setNamespace=vi.fn();api.setNamespaceBlocked=vi.fn();
    const sales={name:'sales',title:'Sales',ownerId:'owner',status:'active',namespaceId:'a'.repeat(64)};
    api.listNamespaces.mockResolvedValue({items:[sales]});
    api.supportsReleases=vi.fn(async()=>true);
    api.supportsWorkspaceGlobalReleases=vi.fn(async()=>true);
    const user=userEvent.setup();
    render(<StudioApp api={api} mode="development" subject="owner"/>);
    const studio=await screen.findByRole('region',{name:'Studio'});
    await user.click(await within(studio).findByRole('button',{name:'Global releases'}));
    expect(await screen.findByText('Release global sales')).toBeTruthy();
    expect(screen.getByLabelText('Current namespace').value).toBe(sales.namespaceId);
    const selected=screen.getByRole('region',{name:'Sales'});
    await user.click(within(selected).getByRole('button',{name:'Namespace releases'}));
    expect(await screen.findByText('Release namespace sales')).toBeTruthy();
    expect(api.setNamespace).not.toHaveBeenCalledWith('global');
  });
  test('opens the management section selected by a deep link', async () => {
    window.history.replaceState({}, '', '/?section=connectors');
    const api = catalogAPI();
    try {
      render(<StudioApp api={api} mode="development" subject="owner" />);
      expect(await screen.findByRole('button', { name: 'New connector', exact:true })).toBeTruthy();
      await waitFor(() => expect(api.listConnectors).toHaveBeenCalled());
    } finally {
      window.history.replaceState({}, '', '/');
    }
  });
  test('opens the created component directly in root SQL', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    api.listNamespaces.mockResolvedValue({items:[{namespaceId:'a'.repeat(64),ownerId:'owner',name:'general',title:'General',status:'active'}]});
    api.createComponent = vi.fn().mockResolvedValue({id:'created',title:'New reader',slug:'new-reader',defaultConnectorName:'reporting'});
    api.listVersions = vi.fn().mockResolvedValue({items:[]});
    render(<StudioApp api={api} mode="development" subject="owner"/>);
    await user.click(screen.getAllByRole('button',{name:'Components',exact:true}).find((item)=>item.closest('.bp6-tree-node')));
    await screen.findByRole('heading',{name:'No components yet'});
    await user.click(screen.getAllByRole('button',{name:'New component'})[0]);
    await user.type(screen.getByLabelText('Component title'),'New reader');
    await user.click(await screen.findByRole('button',{name:'Active connector',exact:true}));
    await user.click(await screen.findByRole('menuitem',{name:'reporting · sqlite',exact:true}));
    await user.click(screen.getByRole('button',{name:'Create component'}));
    expect(await screen.findByRole('heading',{name:'Root SQL'})).toBeTruthy();
    expect(screen.getByRole('main',{name:'Component editor'})).toBeTruthy();
    await waitFor(()=>expect(screen.queryByRole('dialog',{name:'New component'})).toBeNull());
    expect(api.listVersions).toHaveBeenCalledWith('created',{limit:100});
    expect(api.createComponent).toHaveBeenCalledTimes(1);
    await user.clear(screen.getByLabelText('Root view identifier'));
    await user.type(screen.getByLabelText('Root view identifier'),'customers');
    await user.selectOptions(screen.getByLabelText('Component visibility'),'internal');
    await waitFor(()=>expect(screen.getByLabelText('Root view identifier').value).toBe('customers'));
    expect(screen.getByLabelText('Component visibility').value).toBe('internal');
    expect(api.listVersions).toHaveBeenCalledTimes(1);
  });

  test('allows keyboard activation of sidebar navigation', async () => {
    const user = userEvent.setup();
    render(<StudioApp api={catalogAPI()} mode="development" subject="owner" />);
    const target = screen.getByRole('button', { name: 'Connectors', exact: true });
    target.focus();
    await user.keyboard('{Enter}');
    expect(await screen.findByRole('button', { name: 'New connector', exact:true })).toBeTruthy();
  });
  test('uses one current namespace selector for the component catalog', async () => {
    localStorage.clear();
    const user = userEvent.setup();
    const api = catalogAPI();
    api.config = { apiBaseURL: 'http://namespace-ui.test' };
    api.setNamespace = vi.fn();
    api.setNamespaceBlocked = vi.fn();
    api.listNamespaces.mockResolvedValue({ items: [
      { name: 'alpha', title: 'Alpha', ownerId: 'owner', status: 'active', namespaceId: 'a'.repeat(64) },
      { name: 'beta', title: 'Beta', ownerId: 'owner', status: 'active', namespaceId: 'b'.repeat(64) },
    ] });
    render(<StudioApp api={api} mode="development" subject="owner" />);
    await waitFor(() => expect(api.setNamespace).toHaveBeenLastCalledWith('a'.repeat(64)));
    await user.click(screen.getAllByText('Components').find((item) => item.closest('.bp6-tree-node')));
    const selector = screen.getByRole('combobox', { name: 'Current namespace' });
    expect(screen.queryByRole('combobox', { name: 'Filter components by namespace' })).toBeNull();
    await user.selectOptions(selector, 'b'.repeat(64));
    await waitFor(() => expect(api.setNamespace).toHaveBeenLastCalledWith('b'.repeat(64)));
    expect(localStorage.getItem('studio:namespace:http://namespace-ui.test:owner')).toBe('b'.repeat(64));
  });
  test('keeps namespace deletion visible until its request finishes', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    let finish;
    api.deleteNamespace = vi.fn(() => new Promise((resolve) => { finish = resolve; }));
    api.listNamespaces.mockResolvedValue({ items: [{ name: 'owned', title: 'Owned', ownerId: 'owner', status: 'active', canManage: true, etag: 3 }] });
    render(<StudioApp api={api} mode="development" subject="owner" />);
    await user.click(await screen.findByText('Namespaces'));
    await user.click(await screen.findByRole('button', { name: 'Delete namespace',exact:true }));
    await user.click(await screen.findByRole('button', { name: 'Confirm deletion' }));
    await user.keyboard('{Escape}');
    expect(screen.getByRole('button', { name: 'Confirm deletion' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Cancel' }).disabled).toBe(true);
    expect(api.deleteNamespace).toHaveBeenCalledTimes(1);
    finish();
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Confirm deletion' })).toBeNull());
  });
  test('shows view-only namespace actions for viewers and management actions for owners', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    api.listNamespaces.mockResolvedValue({ items: [
      { name: 'shared', title: 'Shared', ownerId: 'other', status: 'active', canManage: false },
      { name: 'owned', title: 'Owned', ownerId: 'owner', status: 'active', canManage: true },
    ] });
    render(<StudioApp api={api} mode="development" subject="owner" />);
    await user.click(await screen.findByText('Namespaces'));
    const row=await screen.findByText('Shared');
    if(!row.closest('tr').classList.contains('selected-row'))await user.click(row);
    await user.click(screen.getByRole('button',{name:'Edit namespace',exact:true}));
    expect(await screen.findByRole('dialog',{name:'Namespace settings'})).toBeTruthy();
    expect(screen.queryByRole('button',{name:'Save',exact:true})).toBeNull();
    expect(screen.getByLabelText('Display title',{exact:true}).readOnly).toBe(true);
  });
  test('offers authenticated sign-out and preserves a retry on revocation failure', async () => {
    const user=userEvent.setup();
    const onSignOut=vi.fn().mockRejectedValueOnce(new Error('Identity service unavailable')).mockResolvedValueOnce();
    render(<StudioApp api={catalogAPI()} mode="authenticated" subject="owner" onSignOut={onSignOut}/>);
    await user.click(screen.getByRole('button',{name:'Sign out'}));
    expect((await screen.findByRole('alert')).textContent).toContain('Identity service unavailable');
    await user.click(screen.getByRole('button',{name:'Try again'}));
    await waitFor(()=>expect(onSignOut).toHaveBeenCalledTimes(2));
  });
  test('submits server-side search and renders a filter-aware empty state', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    render(<StudioApp api={api} mode="development" subject="owner" />);

    await user.click(await screen.findByText('Connectors'));
    const selectedNav=screen.getAllByText('Connectors').find((item)=>item.closest('.bp6-tree-node'));
    expect(selectedNav.closest('.bp6-tree-node').className).toContain('bp6-tree-node-selected');
    const search = await screen.findByRole('textbox', { name: 'Find connector, driver, or owner' });
    await user.type(search, 'missing');
    await user.click(screen.getByRole('button', { name: 'Search' }));

    await waitFor(()=>expect(screen.queryByText('reporting')).toBeNull());
    expect(api.listConnectors).toHaveBeenCalledWith(expect.objectContaining({ query: 'missing', limit: 25, offset: 0 }));

    await user.clear(search);await user.click(screen.getByRole('button',{name:'Search',exact:true}));
    await waitFor(() => expect(screen.getByText('reporting')).toBeTruthy());
  });

  test('filters lifecycle state through the catalog operation', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    render(<StudioApp api={api} mode="development" subject="owner" />);

    await user.click(await screen.findByText('Connectors'));
    await user.click(await screen.findByRole('button',{name:'Status',exact:true}));
    await user.click(await screen.findByText('Disabled',{exact:true}));
    await user.click(screen.getByRole('button',{name:'Search',exact:true}));

    await waitFor(()=>expect(screen.queryByText('reporting')).toBeNull());
    expect(api.listConnectors).toHaveBeenCalledWith(expect.objectContaining({ status: 'disabled', limit: 25, offset: 0 }));
  });

  test('keeps a stale lifecycle change unapplied and offers catalog refresh', async () => {
    const user = userEvent.setup();
    const api = catalogAPI();
    api.disableConnector.mockRejectedValue(Object.assign(new Error('connector etag does not match'), { code: 'conflict' }));
    render(<StudioApp api={api} mode="development" subject="owner" />);

    await user.click(await screen.findByText('Connectors'));
    await screen.findByText('reporting');
    await user.click(await screen.findByRole('button', { name: 'Activate or disable',exact:true }));

    expect(await screen.findByText('connector etag does not match')).toBeTruthy();
    expect(api.disableConnector).toHaveBeenCalledWith('reporting', 2);
    const callsBeforeRefresh = api.listConnectors.mock.calls.length;
    await user.click(screen.getByRole('button', { name: 'Refresh',exact:true }));
    await waitFor(() => expect(api.listConnectors.mock.calls.length).toBeGreaterThan(callsBeforeRefresh));
  });
});

test('shared Forge runtime lazily loads and retains visited workspace state',async()=>{
 const user=userEvent.setup(),api=catalogAPI();
 render(<StudioApp api={api} mode="development" subject="retained-owner"/>);
 await user.click(screen.getByRole('button',{name:'Connectors',exact:true}));
 const search=await screen.findByRole('textbox',{name:'Find connector, driver, or owner'});
 await user.type(search,'keep this filter');
 const reads=api.readManagementResource.mock.calls.filter(([uri])=>uri==='window://datastudio/connectors').length;
 await user.click(screen.getByRole('button',{name:'Namespaces',exact:true}));
 await screen.findByRole('button',{name:'New namespace',exact:true});
 expect(screen.queryByRole('textbox',{name:'Find connector, driver, or owner'})).toBeNull();
 const hidden=document.querySelector('[role="tabpanel"][aria-label="connectors"]');
 expect(hidden.hidden).toBe(true);expect(hidden.hasAttribute('inert')).toBe(true);
 await user.click(screen.getByRole('button',{name:'Connectors',exact:true}));
 expect(screen.getByRole('textbox',{name:'Find connector, driver, or owner'}).value).toBe('keep this filter');
 expect(api.readManagementResource.mock.calls.filter(([uri])=>uri==='window://datastudio/connectors')).toHaveLength(reads);
 expect(api.readManagementResource.mock.calls.some(([uri])=>uri==='window://datastudio/security')).toBe(false);
 expect(document.querySelector('[data-forge-workspace-runtime="true"]')).toBeTruthy();
});
test('shared workspace retention never carries a form into another namespace',async()=>{
 const user=userEvent.setup(),api=catalogAPI(),first='a'.repeat(64),second='b'.repeat(64);
 api.setNamespace=vi.fn();api.setNamespaceBlocked=vi.fn();
 api.listNamespaces.mockResolvedValue({items:[{namespaceId:first,name:'alpha',title:'Alpha',ownerId:'owner',status:'active'},{namespaceId:second,name:'beta',title:'Beta',ownerId:'owner',status:'active'}]});
 render(<StudioApp api={api} mode="development" subject="namespace-retention-owner"/>);
 await waitFor(()=>expect(api.setNamespace).toHaveBeenCalledWith(first));
 await user.click(screen.getByRole('button',{name:'Connectors',exact:true}));
 await user.type(await screen.findByRole('textbox',{name:'Find connector, driver, or owner'}),'alpha-only');
 await user.selectOptions(screen.getByLabelText('Current namespace'),second);
 await waitFor(()=>expect(api.setNamespace).toHaveBeenLastCalledWith(second));
 expect((await screen.findByRole('textbox',{name:'Find connector, driver, or owner'})).value).toBe('');
 expect(screen.queryByDisplayValue('alpha-only')).toBeNull();
});
