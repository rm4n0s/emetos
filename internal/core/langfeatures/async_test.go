package langfeatures_test

import (
	"context"
	"testing"

	"github.com/rm4n0s/errors"

	. "github.com/rm4n0s/emetos/internal/core/langfeatures"
)

// brokenProvider fails every request with an error it makes when it is asked, on the goroutine the registry asks it on.
type brokenProvider struct{}

func (brokenProvider) ProvideHover(context.Context, Document, Position) (*Hover, error) {
	return nil, errors.New("TestHoverBroke", "the hover provider failed")
}

func (brokenProvider) ProvideWorkspaceSymbols(context.Context, string) ([]WorkspaceSymbol, error) {
	return nil, errors.New("TestSymbolsBroke", "the workspace symbol provider failed")
}

func (brokenProvider) CanResolveSymbol(WorkspaceSymbol) bool { return false }

func (brokenProvider) ResolveWorkspaceSymbol(_ context.Context, s WorkspaceSymbol) (WorkspaceSymbol, error) {
	return s, nil
}

// TestProviderErrorsKeepTheRouteOfTheRequest asks providers that fail on the goroutines the registry starts for them: the route of each
// error starts at the method of the registry that was asked, as if it had called the provider itself (errors.Async).
func TestProviderErrorsKeepTheRouteOfTheRequest(t *testing.T) {
	doc := docOf("go", "/w/a.go", "package a\n")
	tests := []struct {
		name  string
		ask   func(reg *Registry) []ProviderError
		route string
	}{
		{"the providers asked together", func(reg *Registry) []ProviderError {
			_, errs := reg.Hover(context.Background(), doc, Position{})
			return errs
		}, "Registry.Hover->fanOut[...]->fanOut[...].func1->Registry.Hover.func1->brokenProvider.ProvideHover.TestHoverBroke"},
		{"each hover as it comes", func(reg *Registry) []ProviderError {
			return reg.HoverEach(context.Background(), doc, Position{}, func(HoverResult) {})
		}, "Registry.HoverEach->Registry.HoverEach.func1->brokenProvider.ProvideHover.TestHoverBroke"},
		{"the symbols of the workspace", func(reg *Registry) []ProviderError {
			_, errs := reg.WorkspaceSymbols(context.Background(), "x")
			return errs
		}, "Registry.WorkspaceSymbols->Registry.WorkspaceSymbols.func1->brokenProvider.ProvideWorkspaceSymbols.TestSymbolsBroke"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := NewRegistry()
			reg.RegisterHover("fine", Selector{}, &fakeProvider{hover: &Hover{Contents: []Markup{{Value: "fine"}}}})
			reg.RegisterHover("broken", Selector{}, brokenProvider{})
			reg.RegisterWorkspaceSymbols("broken", brokenProvider{})
			errs := tt.ask(reg)
			if len(errs) != 1 || errs[0].Owner != "broken" {
				t.Fatalf("errors = %+v, want the one of the broken provider", errs)
			}
			appErr, ok := errors.FromError(errs[0].Err)
			if !ok {
				t.Fatalf("expected *errors.Error, got %T: %v", errs[0].Err, errs[0].Err)
			}
			// the whole route, from the method that was asked down to the Tag: no frame of the goroutine is between them
			if !appErr.HasRoute(tt.route) {
				t.Errorf("unexpected failure path: %s, want %s", appErr.Route(), tt.route)
			}
		})
	}
}
