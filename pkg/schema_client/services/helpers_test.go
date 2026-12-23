package services

import (
	"errors"
	"net/http"
	"regexp"
	"testing"

	problem "github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/helpers/problem"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/models"
)

func TestErrorDetailHelpers(t *testing.T) {
	tests := []struct {
		name   string
		detail problem.ErrorDetail
		in     string
		loc    string
	}{
		{name: "body", detail: bodyError("schemaUrl", "required", "is required"), in: "body", loc: "#/schemaUrl"},
		{name: "path", detail: pathError("id", "required", "is required"), in: "path", loc: "#/id"},
		{name: "query", detail: queryError("q", "required", "is required"), in: "query", loc: "#/q"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.detail.In != tt.in || tt.detail.Location != tt.loc {
				t.Fatalf("detail = %#v, want %s %s", tt.detail, tt.in, tt.loc)
			}
		})
	}
}

func TestValidateSchemaID(t *testing.T) {
	if err := validateSchemaID("schema-1"); err != nil {
		t.Fatalf("validateSchemaID(valid) error = %v", err)
	}

	err := validateSchemaID("")
	var p problem.ProblemJSON
	if !errors.As(err, &p) || p.Status != http.StatusBadRequest {
		t.Fatalf("error = %v, want bad request problem", err)
	}

	err = validateSchemaID("bad\x00id")
	if !errors.As(err, &p) || p.Status != http.StatusBadRequest {
		t.Fatalf("error = %v, want bad request problem", err)
	}
}

func TestDeriveOrganisationURI(t *testing.T) {
	if got := deriveOrganisationURI(nil); got != "" {
		t.Fatalf("deriveOrganisationURI(nil) = %q, want empty", got)
	}
	if got := deriveOrganisationURI(&models.Schema{Organisation: &models.Organisation{Uri: " https://example.org/org "}}); got != "https://example.org/org" {
		t.Fatalf("deriveOrganisationURI(org) = %q", got)
	}
	orgID := " https://example.org/id "
	if got := deriveOrganisationURI(&models.Schema{OrganisationID: &orgID}); got != "https://example.org/id" {
		t.Fatalf("deriveOrganisationURI(id) = %q", got)
	}
}

func TestSourceMetaPublicSchemaURLUsesConfiguredBase(t *testing.T) {
	t.Setenv("SOURCEMETA_PUBLIC_SCHEMA_BASE_URL", "https://static.don.projects.digilab.network/schemas/")

	got := sourceMetaPublicSchemaURL("/schemas/api-register/pdok/Test Schema")
	want := "https://static.don.projects.digilab.network/schemas/api-register/pdok/Test%20Schema"
	if got != want {
		t.Fatalf("sourceMetaPublicSchemaURL() = %q, want %q", got, want)
	}
}

func TestSourceMetaPublicSchemaURLFallsBackToDefault(t *testing.T) {
	for _, value := range []string{"", "   "} {
		t.Setenv("SOURCEMETA_PUBLIC_SCHEMA_BASE_URL", value)

		got := sourceMetaPublicSchemaURL("/schemas/api-register/pdok/Test Schema")
		want := "https://static.developer.overheid.nl/schemas/api-register/pdok/Test%20Schema"
		if got != want {
			t.Fatalf("sourceMetaPublicSchemaURL() with %q = %q, want %q", value, got, want)
		}
	}
}

func TestSourceMetaPublicSchemaURLTrimsConfiguredBase(t *testing.T) {
	t.Setenv("SOURCEMETA_PUBLIC_SCHEMA_BASE_URL", "  https://example.org/basis/  ")

	got := sourceMetaPublicSchemaURL("schemas/a/b")
	want := "https://example.org/basis/a/b"
	if got != want {
		t.Fatalf("sourceMetaPublicSchemaURL() = %q, want %q", got, want)
	}
}

func TestSourceMetaSchemaIDIsShortID(t *testing.T) {
	pattern := regexp.MustCompile(`^[0-9A-Za-z_-]{9}$`)
	first := sourceMetaSchemaID("a")
	second := sourceMetaSchemaID("a")
	if !pattern.MatchString(first) || !pattern.MatchString(second) {
		t.Fatalf("sourceMetaSchemaID() = %q, %q; want 9 URL-safe characters", first, second)
	}
	if first == second {
		t.Fatalf("sourceMetaSchemaID() gave the same ID twice: %q", first)
	}
}
