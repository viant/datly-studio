import nativeNavigation from './nativeNavigation.json' with {type:'json'};
import React, { lazy, Suspense, useCallback, useEffect, useId, useState } from 'react';
import { ForgeThemeBoundary, ForgeThemeProvider } from 'forge/theme';
import { Button, Callout, HTMLSelect, InputGroup, Navbar, Spinner, Tag, Tree } from '@blueprintjs/core';
import { WorkspaceRuntimeSurface, PersistentWindowContent } from 'forge/components';
import { ManagementWindow } from './ManagementWindow.jsx';
import { managementSection } from './managementNavigation.js';
import { useNamespaceWorkspace } from './useNamespaceWorkspace.js';


const noExtensions = [];
const ReleaseWorkspace = lazy(() => import('./ReleaseWorkspace.jsx'));
function WorkspaceContent({active,render}) {
  const [host,setHost] = useState(null);
  return <><div ref={setHost} className="studio-workspace-content"/><PersistentWindowContent host={active?host:null}>{render()}</PersistentWindowContent></>;
}
const nativeSections = ['audit', 'connectors', 'namespaces', 'overview', 'runtime', 'components', 'schema', 'skills', 'security', 'builder', 'releases', 'global-releases'];
const studioSections = new Set(['namespaces', 'connectors', 'schema', 'global-releases']);
// Shell sections select host-owned windows; they are not window-originated aliases.
const nativeWindowNames = {components:'component-catalog', builder:'reader-workbench'};

// StudioApp is intentionally only a Forge composition. Its data boundary is
// StudioAPI, which maps one-for-one to the public Studio SDK operation names.
export function StudioApp({ api, mode, subject, brand = 'Data Studio', extensions = noExtensions, renderNamespaceSkills, onSignOut }) {
  const workspaceId = useId();
  const [skillEditing, setSkillEditing] = useState(false);
  const [section, setSection] = useState(() => managementSection(globalThis.location?.search, extensions));
  const [error, setError] = useState('');
  const [signingOut, setSigningOut] = useState(false);
  const [signOutError, setSignOutError] = useState('');
  const [navigationOpen, setNavigationOpen] = useState(() => typeof window === 'undefined' || !window.matchMedia?.('(max-width: 720px)').matches);
  const [navigationQuery, setNavigationQuery] = useState('');
  const [builderReport, setBuilderReport] = useState(null);
  const [releaseSelection, setReleaseSelection] = useState(null);
  const namespaceWorkspace = useNamespaceWorkspace(api, subject, skillEditing || section === 'builder' || section === 'security' || extensions.some((item) => item.id === section));
  const currentNamespaceId = namespaceWorkspace.current?.namespaceId;
  const currentNamespaceName = namespaceWorkspace.current?.name;
  const namespaceLabel = namespaceWorkspace.current?.title || currentNamespaceName || 'Namespace';
  const [releaseAvailability, setReleaseAvailability] = useState(null);
  useEffect(() => {
    let active = true;
    if (!namespaceWorkspace.ready || !currentNamespaceId || !currentNamespaceName) return;
    if (typeof api.supportsReleases !== 'function') {
      setReleaseAvailability({namespaceId: currentNamespaceId, namespace: false, global: false});
      return;
    }
    const namespaceCapability = api.supportsReleases(currentNamespaceName);
    const globalCapability = api.supportsWorkspaceGlobalReleases?.(currentNamespaceName) ?? false;
    Promise.all([namespaceCapability, globalCapability]).then(([namespace, global]) => {
      if (active) setReleaseAvailability({namespaceId: currentNamespaceId, namespace: namespace === true, global: global === true});
    }).catch(() => {
      if (active) setReleaseAvailability({namespaceId: currentNamespaceId, namespace: false, global: false});
    });
    return () => { active = false; };
  }, [api, namespaceWorkspace.ready, currentNamespaceId, currentNamespaceName]);
  const available = namespaceWorkspace.ready && releaseAvailability?.namespaceId === currentNamespaceId ? releaseAvailability : null;
  const hasReleases = id => id === 'global-releases' ? available?.global : id === 'releases' ? available?.namespace : true;
  const selectedSection = section;
  const onManagementOperation = useCallback((operation) => {
    if (['namespaces.create', 'namespaces.update', 'namespaces.delete'].includes(operation)) return namespaceWorkspace.refresh?.();
  }, [namespaceWorkspace.refresh]);
  const openBuilder = (report) => { setBuilderReport(report); setSection('builder'); };
  const editReleaseInNamespace = async key => {
    const matches = namespaceWorkspace.items.filter(item => item.name === key.namespace);
    if (matches.length !== 1) throw new Error('Choose an accessible, unambiguous source namespace to edit this release.');
    const id = matches[0].namespaceId;
    setReleaseSelection({namespaceId: id, key});
    if (!await namespaceWorkspace.select(id)) setReleaseSelection(null);
  };
  const navigate = (target, discardConfirmed = false) => {
    if (!target) return;
    if (skillEditing && target !== section && !discardConfirmed) { setError('Close the editor before leaving this workspace.'); return; }
    if (target !== section) setReleaseSelection(null);
    setSection(target);
    if (typeof window !== 'undefined' && window.matchMedia?.('(max-width: 720px)').matches) setNavigationOpen(false);
  };
  const signOut = async () => {
    if (!onSignOut) return;
    setSigningOut(true);
    setSignOutError('');
    try { await onSignOut(); }
    catch (cause) { setSignOutError(cause?.message || 'Sign out failed. Try again.'); }
    finally { setSigningOut(false); }
  };
  const extensionNavigation = extensions.map((extension) => ({ id: extension.id, label: extension.label, icon: extension.icon, className: `studio-nav-extension studio-nav-${extension.id}`, section: extension.id, isSelected: section === extension.id }));
  const nativeNode = (item) => ({id:item.id,label:item.title,icon:item.icon,className:`studio-nav-${item.id}`,section:item.section||item.id,isSelected:section===(item.section||item.id)||(item.id==='components'&&section==='builder'),...(item.children?{childNodes:item.children.map(nativeNode)}:{})});
  const nodes = [...nativeNavigation.menus.map(nativeNode), ...extensionNavigation];
  if (available?.global) nodes.push(nativeNode({id:'global-releases',title:'Global releases',icon:'globe-network'}));
  if (available?.namespace) nodes.push(nativeNode({id:'releases',title:'Namespace releases',icon:'projects'}));
  const filteredNodes = nodes.filter(item => item.label.toLowerCase().includes(navigationQuery.toLowerCase()) ||
    item.childNodes?.some(child => child.label.toLowerCase().includes(navigationQuery.toLowerCase())));
  const navigationButton = node => <Button className="studio-navigation-label" minimal aria-current={node.isSelected ? 'page' : undefined}
    onClick={event => { event.stopPropagation(); navigate(node.section); }}>{node.label}</Button>;
  const navigationGroup = (label, entries) => entries.length > 0 && <section className="studio-navigation-group" aria-label={label}>
    <h2>{label}</h2>
    <Tree className="studio-tree" contents={entries.map(node => ({...node, label: navigationButton(node),
      childNodes: node.childNodes?.map(child => ({...child,label:navigationButton(child)}))}))}
      onNodeClick={node => navigate(node.section)}/>
  </section>;
  return <ForgeThemeProvider><ForgeThemeBoundary windowKey="datly-studio">
    <div className="studio-app">
    <Navbar className="studio-navbar"><Navbar.Group align="left"><Navbar.Heading>{brand}</Navbar.Heading><Navbar.Divider/>
      <Button icon="menu" minimal title="Toggle navigation" onClick={() => setNavigationOpen((open) => !open)} />
      {namespaceWorkspace.enabled && <label className="studio-namespace-field"><span>Namespace</span><HTMLSelect className="studio-namespace-selector" aria-label="Current namespace" value={currentNamespaceId || ''} disabled={!namespaceWorkspace.ready || skillEditing} onChange={(event) => { setReleaseSelection(null); namespaceWorkspace.select(event.target.value); }}><option value="" disabled>{namespaceWorkspace.ready ? 'Choose namespace' : 'Loading namespaces…'}</option>{namespaceWorkspace.items.map((item) => <option key={item.namespaceId} value={item.namespaceId}>{namespaceWorkspace.items.filter((row) => (row.title || row.name) === (item.title || item.name)).length > 1 ? `${item.title || item.name} · ${item.name} · ${item.ownerId}` : item.title || item.name}</option>)}</HTMLSelect></label>}
    </Navbar.Group><Navbar.Group align="right"><Tag className="studio-identity-tag" minimal intent={mode === 'development' ? 'warning' : 'success'}>{mode === 'development' ? 'Development user' : subject || 'Authenticated user'}</Tag>{onSignOut && <Button className="studio-signout" title="Sign out" aria-label="Sign out" minimal icon="log-out" loading={signingOut} onClick={signOut}>Sign out</Button>}</Navbar.Group></Navbar>
    {signOutError && <Callout className="studio-signout-error" intent="danger" role="alert" title="Could not sign out">{signOutError}<Button small minimal intent="danger" onClick={signOut}>Try again</Button></Callout>}
    {skillEditing && error && <Callout intent="warning" role="alert">{error}</Callout>}
    {namespaceWorkspace.error && <Callout intent="warning" role="alert">{namespaceWorkspace.error}{!namespaceWorkspace.synchronizationError && <Button small minimal icon="refresh" disabled={!namespaceWorkspace.canRetry} onClick={namespaceWorkspace.refresh}>Retry namespaces</Button>}</Callout>}
    <div className="studio-app-body">
    {navigationOpen && <button type="button" className="studio-sidebar-scrim" aria-label="Close navigation" onClick={() => setNavigationOpen(false)}/>}
    {navigationOpen && <aside className="studio-sidebar"><InputGroup leftIcon="search" placeholder="Find Studio resource" value={navigationQuery} onChange={(event) => setNavigationQuery(event.target.value)} />
      {navigationGroup('Studio', filteredNodes.filter(node => studioSections.has(node.id)))}
      {navigationGroup(namespaceLabel, filteredNodes.filter(node => !studioSections.has(node.id)))}
    </aside>}
    <WorkspaceRuntimeSurface key={currentNamespaceId||'unscoped'} className="studio-workspace-runtime"
      tabProps={{visibility:'never'}}
      panelProps={{id:`studio-${workspaceId}`,entries:[...nativeSections.filter(id => id === section || hasReleases(id)).map(windowId=>({windowId,label:windowId,kind:'window'})),...extensions.map(extension=>({windowId:extension.id,label:extension.label,kind:'extension'}))],selectedId:selectedSection,className:'studio-workspace-panel',
        renderContent:(entry,{active})=><WorkspaceContent active={active} render={()=>{
          const target=entry.windowId;
          if(namespaceWorkspace.enabled&&!currentNamespaceId&&!['namespaces','connectors','schema'].includes(target))return <main className="studio-main"><Callout title="Choose a namespace">Select an available namespace above, or create one in Namespaces.</Callout></main>;
          if(!nativeSections.includes(target))return extensions.find(extension=>extension.id===target)?.render({api,mode,subject,navigate,openComponent:openBuilder,currentNamespace:namespaceWorkspace.current,namespaceItems:namespaceWorkspace.items});
          if (target === 'releases' || target === 'global-releases') {
            const global = target === 'global-releases';
            if (!hasReleases(target)) return <main className="studio-main">{available ?
              <Callout intent="warning">{global ? 'Global releases are unavailable in this workspace.' : 'Releases are unavailable in this namespace.'}</Callout> :
              <div role="status"><Spinner size={20}/> Checking release access…</div>}</main>;
            return <main className="studio-management-host studio-release-workspace" aria-label={global ? 'Global releases' : namespaceLabel + ' releases'}>
              <div className="studio-release-scope">{global ? 'All namespaces in this workspace' : namespaceLabel}</div>
              <Suspense fallback={<div role="status"><Spinner size={20}/> Opening releases…</div>}>
                <ReleaseWorkspace api={api} namespace={currentNamespaceName} scope={global ? 'global' : available?.global ? 'namespace' : undefined}
                  initialChannel={global && releaseSelection?.namespaceId === currentNamespaceId ? releaseSelection.key : undefined}
                  onEditInNamespace={global ? editReleaseInNamespace : undefined}/>
              </Suspense>
            </main>;
          }
          return <div className={target==='builder'?'studio-reader-host':'studio-management-host'} role={target==='builder'?undefined:'main'}>
            <ManagementWindow key={target==='builder'?`${builderReport?.id||''}:${builderReport?.versionNo||''}:${builderReport?.sourceRevision??''}`:target} api={api} disabled={namespaceWorkspace.enabled&&!namespaceWorkspace.ready}
              uri={`window://datastudio/${nativeWindowNames[target] || target}`}
              parameters={{subject,currentNamespace:namespaceWorkspace.current,report:builderReport,hasNamespaceSkillsRenderer:Boolean(renderNamespaceSkills)}}
              renderSlots={renderNamespaceSkills?{'namespace-skills':props=>renderNamespaceSkills({api,namespace:namespaceWorkspace.current,subject,onDirtyChange:props.onDirtyChange})}:undefined}
              onDirtyChange={value=>{if(target===section)setSkillEditing(value);}}
              instanceKey={`native-datastudio-${target}`} onOperationCompleted={onManagementOperation}
              onNavigate={(next,parameters)=>{
                if(next==='builder')return openBuilder(parameters.report);
                if(target==='builder'&&next==='components'&&parameters?.discardConfirmed===true)setBuilderReport(null);
                navigate(next,parameters?.discardConfirmed===true);
              }}/>
          </div>;
        }}/>}}/>
    </div></div>
  </ForgeThemeBoundary></ForgeThemeProvider>;
}
