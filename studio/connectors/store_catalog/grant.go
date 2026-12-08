package store_catalog

// ConnectorNamespaceGrant is bound only by the internal catalog.
func (in *Input) ConnectorNamespaceGrant() (subject, namespace string, catalog, includeScoped bool) {
	if !in.Scoped || !in.ForView {
		return "", "", false, false
	}
	return in.Subject, in.ReaderNamespace, in.ReaderNamespace == "" && in.Name == "", in.IncludeScoped
}
