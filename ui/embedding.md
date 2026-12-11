# Embedding Datly Studio

The UI package exposes a small SDK instead of requiring host projects to fork
the application shell.

```jsx
import React from 'react';
import { createStudioSDK, defineStudioExtension, mountStudio } from 'datly-studio-ui';

const sdk = createStudioSDK().register(defineStudioExtension({
  id: 'acme.audit',
  label: 'Audit',
  icon: 'history',
  order: 600,
  render: ({ api, subject, navigate, openComponent }) => (
    <AuditWorkspace api={api} subject={subject} onOpenComponent={openComponent}/>
  ),
}));

mountStudio(document.getElementById('root'), { config, sdk });
```

Extension IDs are canonical and globally unique. A workspace receives the
public Studio API, authenticated subject, navigation function, and component
launcher. Extensions do not reach into `StudioApp` state.

Go hosts register linked Datly authorization handlers explicitly:

```go
catalog, err := (host.Config{PredicatePackages: []predicatecatalog.Package{{
    Alias: "acmeiam",
    Path:  "example.com/acme/iam/authorization",
    Types: []reflect.Type{
        reflect.TypeFor[authorization.CustomerRead](),
    },
}}}).PredicateCatalog()
```

Only registered package/type pairs appear in the Security workspace and may be
activated in `authorization_predicates`.

### Namespace selection in an authoring host

The native Namespaces window keeps its existing list, editor and policy actions.
A row click or the keyboard-accessible Title action emits the chosen namespace
record through ResourceWindow's existing `onComplete` callback. The host owns
whether that result activates a workspace; it may return `false` to cancel.
No namespace update, role edit or other persistence call is made by selection.

```jsx
<ManagementWindow
  api={api}
  uri="window://datastudio/namespaces"
  instanceKey={`namespace-page-${currentNamespace.name}`}
  parameters={{currentNamespace}}
  onComplete={row => selectNamespace(row.name)}
/>
```

The existing datasource `onSuccess` action matches the current namespace in the
visible page and restores its single selection; it clears that page's selection
if the current namespace is absent. It never activates a namespace as a side
effect of loading. Keep the host's existing unsaved-change and access lifecycle.
These interactions are shared across themes. The standalone shell still needs
to supply its own activation callback when it wants workspace switching.
