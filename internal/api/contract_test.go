package api

import (
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func contract(t *testing.T) *openapi3.T {
	t.Helper()
	spec, err := GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestContractIsValid(t *testing.T) {
	spec := contract(t)
	if err := spec.Validate(t.Context(), openapi3.EnableExamplesValidation()); err != nil {
		t.Fatal(err)
	}
}

// Every operation that can answer a key says so, since that is what the
// daemon asks for a checked token on.
func TestSecretOperations(t *testing.T) {
	want := []string{"CreateDestination", "DownloadFiles", "DownloadSettings", "ShowRecoveryKey", "ShowRecoverySheet"}
	var got []string
	for _, item := range contract(t).Paths.Map() {
		for _, op := range item.Operations() {
			if op.Extensions["x-secret"] == true {
				got = append(got, op.OperationID)
			}
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("x-secret operations = %v, want %v", got, want)
	}
}
