// Package studio provides the source resources used to transcribe Studio DQL.
package studio

import (
	"os"

	"github.com/viant/bindly/resource"
)

// SourceResources resolves local SQL assets and studio_dql references to shared
// fragments from the same source checkout.
func SourceResources(studioDir, componentDir string) (*resource.Store, error) {
	resources, err := resource.New().WithDefault(os.DirFS(componentDir))
	if err != nil {
		return nil, err
	}
	if err = resources.Register("studio_dql", os.DirFS(studioDir)); err != nil {
		return nil, err
	}
	return resources, nil
}
