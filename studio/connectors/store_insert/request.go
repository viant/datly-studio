package store_insert

// NewBindingInsert supplies the complete composite key, including an empty global scope.
func NewBindingInsert(row *StoredConnector) *Input {
	row.SetScopeId(row.ScopeId)
	name := &LogicalName{}
	name.SetName(row.Name)
	name.SetBinding([]*StoredConnector{row})
	input := &Input{}
	input.SetScopeId(row.ScopeId)
	input.SetNames([]*LogicalName{name})
	return input
}
