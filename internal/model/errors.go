package model

import (
	"fmt"
	"strings"
)

// YAMLError is a file that is no YAML, or a document that is no mapping.
type YAMLError struct {
	Path, Message string
}

func (e *YAMLError) Error() string { return e.Path + ": " + e.Message }

// DirectoryMissingError is a model folder that is not there.
type DirectoryMissingError struct{ Dir string }

func (e *DirectoryMissingError) Error() string {
	return fmt.Sprintf(`Model directory "%s" does not exist.`, e.Dir)
}

// NoDomainError is a model without a document of kind domain.
type NoDomainError struct{}

func (NoDomainError) Error() string { return "Model contains no `domain` document." }

// SeveralDomainsError is a model with more than one domain; an app has one.
type SeveralDomainsError struct{ Names []string }

func (e *SeveralDomainsError) Error() string {
	return fmt.Sprintf("the model has %d domains (%s), an app has one", len(e.Names), strings.Join(e.Names, ", "))
}

// InvalidLifecycleError is a lifecycle annotation that is not create, mutate or delete.
type InvalidLifecycleError struct{ Name, Lifecycle string }

func (e *InvalidLifecycleError) Error() string {
	return fmt.Sprintf(`%s: "%s" is not a valid lifecycle (create, mutate or delete)`, e.Name, e.Lifecycle)
}
