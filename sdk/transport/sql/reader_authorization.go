package sqltransport

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/datly/authoring/readerbuilder"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/transcribe/dql"
	sqltext "github.com/viant/sqlparser/source"
)

// decodeReaderOperation keeps Studio's authorization flag outside Datly's
// strict predicate decoder. Every remaining field is checked by Datly.
func decodeReaderOperation(raw json.RawMessage) (readerbuilder.Operation, bool, error) {
	var operation readerbuilder.Operation
	if err := json.Unmarshal(raw, &operation); err == nil {
		return operation, false, nil
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return operation, false, err
		}
		var predicate map[string]json.RawMessage
		if json.Unmarshal(fields["predicate"], &predicate) != nil || predicate["auth"] == nil {
			return operation, false, err
		}
		var auth bool
		if err := json.Unmarshal(predicate["auth"], &auth); err != nil {
			return operation, false, err
		}
		delete(predicate, "auth")
		fields["predicate"], err = json.Marshal(predicate)
		if err != nil {
			return operation, false, err
		}
		native, err := json.Marshal(fields)
		if err != nil {
			return operation, false, err
		}
		operation = readerbuilder.Operation{}
		err = json.Unmarshal(native, &operation)
		return operation, auth, err
	}
}

// The pinned Reader Builder attaches the filter and its SQL expansion. Mark
// that exact occurrence with Datly's authorization option before validation.
func markReaderAuthorization(source string, operation readerbuilder.Operation, structure *readerbuilder.Structure, catalog *predicatecatalog.Catalog) (string, error) {
	predicate := operation.Predicate
	if operation.Type != readerbuilder.OperationAddFieldPredicate || predicate == nil ||
		predicate.Name != "handler" || len(predicate.Args) != 1 || predicate.Group < 0 ||
		!predicate.ApplyWhenAbsent || predicate.GroupOperator != "AND" || predicate.CombineOperator != "AND" {
		return "", fmt.Errorf("authorization requires a linked handler with AND grouping")
	}
	if err := checkFirstWhereAuthorizationGroup(source, structure, predicate.View, predicate.Group); err != nil {
		return "", err
	}
	identity := predicate.Args[0]
	separator := strings.LastIndexByte(identity, '.')
	if separator < 1 || !catalog.Contains(identity[:separator], identity[separator+1:]) {
		return "", fmt.Errorf("choose a host-approved authorization predicate")
	}
	declarations, err := dql.DeclarationOccurrences(source)
	if err != nil {
		return "", err
	}
	for _, declaration := range declarations {
		if declaration.Parameter == nil || !strings.EqualFold(declaration.Parameter.Name, predicate.Field) || len(declaration.Predicates) == 0 {
			continue
		}
		occurrence := declaration.Predicates[len(declaration.Predicates)-1]
		option := *occurrence.Predicate
		if option.Group != predicate.Group || option.Name != predicate.Name || len(option.Args) != 1 || option.Args[0] != identity {
			break
		}
		option.Auth = true
		text, err := dql.RenderPredicateOption(&option)
		if err != nil {
			return "", err
		}
		return dql.ApplyPatch(source, occurrence.Span, text)
	}
	return "", fmt.Errorf("the added authorization predicate could not be located")
}

// The ordinary WHERE builder can share its first group with authorization
// only when the authorization condition remains required for every alternative.
func checkFirstWhereAuthorizationGroup(source string, structure *readerbuilder.Structure, view string, group int) error {
	if structure == nil {
		return fmt.Errorf("predicate composition is unavailable")
	}
	for _, composition := range structure.PredicateCompositions {
		if !strings.EqualFold(composition.View, view) {
			continue
		}
		if !whereComposition(source, structure, composition) {
			continue
		}
		if !composition.Editable || len(composition.Terms) == 0 ||
			len(composition.Terms[0].Groups) == 0 || composition.Terms[0].Groups[0] != group {
			break
		}
		return checkAuthorizationConjunction(structure, composition, group)
	}
	return fmt.Errorf("attach authorization to the first regular WHERE predicate group on the target view")
}

// An AND builder can extend an explicit WHERE clause. Use the same SQL
// parser as Reader Builder so HAVING and unparenthesized OR cannot be mistaken
// for the regular WHERE conjunction.
func whereComposition(source string, structure *readerbuilder.Structure, composition readerbuilder.PredicateComposition) bool {
	for _, view := range structure.Views {
		if !strings.EqualFold(view.Name, composition.View) || view.SourceSpan.Start < 0 ||
			composition.SourceSpan.Start < view.SourceSpan.Start || composition.SourceSpan.Start > len(source) {
			continue
		}
		prefix := source[view.SourceSpan.Start:composition.SourceSpan.Start]
		if sqltext.CriteriaBoundary(prefix) < len(strings.TrimSpace(prefix)) {
			// CriteriaBoundary also excludes trailing comments, so confirm a
			// later SQL clause before excluding the builder.
			for _, keyword := range []string{"group by", "having", "qualify", "order by", "limit", "union"} {
				if sqltext.HasTopLevelClause(prefix, keyword) {
					return false
				}
			}
		}
		if composition.BuildKeyword == "WHERE" {
			return true
		}
		where := sqltext.FindTopLevelKeyword(prefix, "where", 0)
		return composition.BuildKeyword == "AND" && where >= 0 &&
			!sqltext.HasTopLevelClause(prefix[where:], "or")
	}
	return false
}

func checkAuthorizationConjunction(structure *readerbuilder.Structure, composition readerbuilder.PredicateComposition, group int) error {
	for i, term := range composition.Terms {
		if (i > 0 && term.Connector != "AND") || (term.Operator != "AND" && slices.Contains(term.Groups, group)) {
			return fmt.Errorf("the WHERE builder must AND-connect authorization to every filter alternative")
		}
	}
	for _, expansion := range structure.PredicateExpansions {
		if strings.EqualFold(expansion.View, composition.View) && expansion.Group == group && expansion.Operator != "AND" {
			return fmt.Errorf("the WHERE group must combine authorization and filters with AND")
		}
	}
	return nil
}

// Group 0 can contain ordinary predicates. Protect marked authorization based
// on compiled declarations when the same editor changes the group's operators.
func checkAuthorizationCompositionEdit(operation readerbuilder.Operation, source string, structure *readerbuilder.Structure) error {
	if operation.Type == readerbuilder.OperationBatch {
		for _, child := range operation.Operations {
			if err := checkAuthorizationCompositionEdit(child, source, structure); err != nil {
				return err
			}
		}
		return nil
	}
	var views []string
	switch operation.Type {
	case readerbuilder.OperationUpdatePredicateGroup:
		if operation.PredicateGroup == nil {
			return nil
		}
		views = operation.PredicateGroup.Views
	case readerbuilder.OperationUpdatePredicateComposition:
		if operation.PredicateComposition == nil {
			return nil
		}
		views = []string{operation.PredicateComposition.View}
	default:
		return nil
	}
	if structure == nil || structure.Component == nil {
		return nil
	}
	groups := map[int]bool{}
	for _, parameter := range spec.EffectiveParameters(structure.Component.Parameters) {
		if parameter == nil {
			continue
		}
		for _, predicate := range parameter.Predicates {
			if predicate != nil && predicate.Auth {
				groups[predicate.Group] = true
			}
		}
	}
	for _, composition := range structure.PredicateCompositions {
		if len(views) != 0 && !slices.ContainsFunc(views, func(view string) bool { return strings.EqualFold(view, composition.View) }) {
			continue
		}
		for _, term := range composition.Terms {
			for _, group := range term.Groups {
				if groups[group] {
					if group != 99 && !whereComposition(source, structure, composition) {
						return fmt.Errorf("the authorization group must remain in a WHERE predicate builder")
					}
					if err := checkAuthorizationConjunction(structure, composition, group); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
