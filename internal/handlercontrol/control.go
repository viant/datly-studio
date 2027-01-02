// Package handlercontrol connects verified namespace management to its running listener.
package handlercontrol

import (
	"context"
	"errors"
)

type Reader struct {
	ComponentID    string `json:"componentId"`
	Version        int    `json:"version"`
	SourceRevision int64  `json:"sourceRevision"`
	SpecHash       string `json:"specHash"`
}

// ReaderRoute is the native GET route and package-qualified output consumed by a linked handler.
type ReaderRoute struct {
	Path       string `json:"path"`
	OutputType string `json:"outputType"`
}
type Revision struct {
	ReaderRoutes []ReaderRoute `json:"readerRoutes,omitempty"`
	Revision     uint64        `json:"revision"`
	Package      string        `json:"package"`
	Fingerprint  string        `json:"fingerprint"`
	Readers      []Reader      `json:"readers"`
}
type Row struct {
	ServingReaders    []Reader   `json:"servingReaders,omitempty"`
	Name              string     `json:"name"`
	AvailableRevision uint64     `json:"availableRevision"`
	ActiveRevision    uint64     `json:"activeRevision"`
	ServingRevision   uint64     `json:"servingRevision"`
	ChannelRevision   uint64     `json:"channelRevision"`
	Verification      string     `json:"verification"`
	Revisions         []Revision `json:"revisions"`
}
type Request struct {
	NamespaceID, OwnerID, Namespace, Actor, Action, Name string
	Revision, Expected                                   uint64
}
type Controller interface {
	ManageHandlers(context.Context, Request) ([]Row, error)
}
type key struct{}
type control struct {
	request    context.Context
	controller Controller
}

func WithController(ctx context.Context, c Controller) context.Context {
	return context.WithValue(ctx, key{}, control{ctx, c})
}

// Manage uses the verified transport lifetime, outside the authoring
// invocation's buffered transaction. Release graphs own their commits.
func Manage(ctx context.Context, req Request) ([]Row, error) {
	v, ok := ctx.Value(key{}).(control)
	if !ok || v.controller == nil {
		return nil, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request, cancel := context.WithCancelCause(v.request)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })
	defer stop()
	return v.controller.ManageHandlers(request, req)
}

var ErrUnavailable = errors.New("namespace handler runtime unavailable")
