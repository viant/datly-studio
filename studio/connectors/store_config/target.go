package store_config

import (
	"errors"
	"github.com/viant/datly-studio/internal/connectorkey"
)

var ErrEditDenied = errors.New("Studio authorization denied")

// SetLocalTarget translates the public identity once for the current-row read and mutation.
func (in *Input) SetLocalTarget(scope, name, subject string, row *StoredConnector) error {
	key, err := connectorkey.Local(scope, name)
	if err != nil || subject == "" {
		return ErrEditDenied
	}
	in.SetScopeId(scope)
	in.SetBindingName(name)
	in.SetPhysicalName(key)
	in.SetActor(subject)
	row.SetName(key)
	return nil
}
