package settings

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPredicateExceptionMatchesOnlyStoredReaderRevision(t *testing.T) {
	const entry = `{"componentId":"sample","versionNo":2,"sourceRevision":3}`
	for _, rows := range []string{
		entry + "," + entry, "null", "{}",
		`{"componentId":"*","versionNo":2,"sourceRevision":3}`,
		`{"componentId":"sample","versionNo":0,"sourceRevision":3}`,
		`{"componentId":"sample","versionNo":2,"sourceRevision":-1}`,
		`{"componentId":"sample","versionNo":2,"sourceRevision":3,"skip":true}`,
	} {
		_, err := Decode(SecurityKey, json.RawMessage(`{"predicateExceptions":[`+rows+`]}`))
		require.Error(t, err, rows)
	}
	value, err := Decode(SecurityKey, json.RawMessage(`{"requireInternalComponents":true,"requireSecurityPredicate":true,"predicatePackages":["example.org/package"],"predicateExceptions":[`+entry+`]}`))
	require.NoError(t, err)
	policy := &Namespace{Security: value.(*Security)}
	for _, key := range []PredicateException{{"other", 2, 3}, {"sample", 1, 3}, {"sample", 2, 4}, {"sample", 2, 0}} {
		require.Same(t, policy, policy.ForReader(key.ComponentID, key.VersionNo, key.SourceRevision))
	}
	for i := 0; i < 2; i++ {
		effective := policy.ForReader("sample", 2, 3)
		require.False(t, effective.Security.RequireSecurityPredicate)
		require.True(t, effective.Security.RequireInternalComponents)
		require.Equal(t, policy.Security.PredicatePackages, effective.Security.PredicatePackages)
		require.True(t, policy.Security.RequireSecurityPredicate)
	}
}
