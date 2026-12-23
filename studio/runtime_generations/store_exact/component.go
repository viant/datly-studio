// Package store_exact is a server-only native Datly reader for one validated
// component version. Successful SDK validation preserves the draft lifecycle;
// the reader accepts that explicit version only with its persisted validation
// timestamp and valid compile status. It never follows the publication alias.
package store_exact

import (
	"embed"
	"github.com/viant/xdatly"
)

const ResourceNamespace = "studio_runtime_generations_store_exact"

//go:embed sql/read.sql
var Resources embed.FS

type Component struct {
	Contract xdatly.Component[Input, Output] `component:"definition,path=/_studio/runtime-definitions/exact,method=GET,connector=studio,view=definition" caseFormat:"lc"`
}

func (Component) EmbedFS() *embed.FS     { return &Resources }
func (Component) EmbedNamespace() string { return ResourceNamespace }

type Input struct {
	ReportID    string    `parameter:"ReportID,kind=query,in=reportId,dataType=string,required=true"`
	VersionNo   int       `parameter:"VersionNo,kind=query,in=versionNo,dataType=int,required=true"`
	NamespaceID string    `parameter:"NamespaceID,kind=query,in=namespaceId,dataType=string,required=false"`
	Has         *InputHas `setMarker:"true" json:"-" sqlx:"-"`
}
type InputHas struct{ ReportID, VersionNo, NamespaceID bool }
type Output struct {
	Definitions []*Definition `parameter:"Definitions,kind=output,in=view,dataType=[]*Definition" view:"definition,type=Definition,table=components,limit=1" sql:"uri=studio_runtime_generations_store_exact:sql/read.sql"`
}
type Definition struct {
	SpecHash             string  `sqlx:"spec_hash"`
	NamespaceID          string  `sqlx:"namespace_id"`
	SourceRevision       int64   `sqlx:"source_revision"`
	OwnerID              string  `sqlx:"owner_id"`
	Namespace            string  `sqlx:"namespace"`
	ResourceCheckEnabled bool    `sqlx:"resource_check_enabled"`
	ReportID             string  `sqlx:"report_id"`
	VersionNo            int     `sqlx:"version_no"`
	ComponentScope       string  `sqlx:"component_scope"`
	ComponentName        string  `sqlx:"component_name"`
	DefaultConnectorName string  `sqlx:"default_connector_name"`
	Driver               string  `sqlx:"driver"`
	DSNTemplate          *string `sqlx:"dsn_template"`
	SecretRef            string  `sqlx:"secret_ref"`
	GeneratedDQL         string  `sqlx:"generated_dql"`
	AuthoredDQL          string  `sqlx:"authored_dql"`
}
