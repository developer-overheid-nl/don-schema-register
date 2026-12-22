package schema_client

import (
	"net/http"

	"github.com/developer-overheid-nl/don-register-common/v2/httpserver"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/models"
)

// MaxSchemaBodyBytes is de maximale grootte van een POST- of PUT-body voor
// schemas: schemaBody bevat een volledig JSON Schema en kan dus groot zijn.
// Gelijk aan de limiet voor het ophalen via schemaUrl.
const MaxSchemaBodyBytes int64 = 10 << 20 // 10 MiB

// Binders per parametertype. De foutmeldingen zijn gelijk aan die van de
// vorige implementatie (gin + tonic + validator); de gedeelde helpers in
// httpserver zorgen daarvoor.

func bindListSchemasParams(r *http.Request, p *models.ListSchemasParams) error {
	q := httpserver.NewQuery(r, "ListSchemasParams")
	q.Int("page", "Page", &p.Page)
	q.Int("perPage", "PerPage", &p.PerPage)
	q.StringPtr("organisation", "Organisation", &p.Organisation)
	q.String("q", "Query", &p.Query)
	q.Strings("dialect", &p.Dialect)
	q.Strings("rootType", &p.RootType)
	if err := q.Err(); err != nil {
		return err
	}
	return httpserver.ValidationError(httpserver.QueryErrorPrefix, httpserver.ValidatePaging("ListSchemasParams", p.Page, p.PerPage))
}

func bindSchemaFiltersParams(r *http.Request, p *models.SchemaFiltersParams) error {
	q := httpserver.NewQuery(r, "SchemaFiltersParams")
	q.StringPtr("organisation", "Organisation", &p.Organisation)
	q.String("q", "Query", &p.Query)
	q.Strings("dialect", &p.Dialect)
	q.Strings("rootType", &p.RootType)
	return q.Err()
}

func bindListOrganisationsParams(r *http.Request, p *models.ListOrganisationsParams) error {
	q := httpserver.NewQuery(r, "ListOrganisationsParams")
	q.Int("page", "Page", &p.Page)
	q.Int("perPage", "PerPage", &p.PerPage)
	q.StringPtr("organisation", "Organisation", &p.Organisation)
	if err := q.Err(); err != nil {
		return err
	}
	return httpserver.ValidationError(httpserver.QueryErrorPrefix, httpserver.ValidatePaging("ListOrganisationsParams", p.Page, p.PerPage))
}

func bindSchemaParams(r *http.Request, p *models.SchemaParams) error {
	p.Id = r.PathValue("id")
	return nil
}

// requiredWithout is "required_without=other": verplicht als other leeg is.
func requiredWithout(typ, field, value, other string) []httpserver.FieldError {
	if value == "" && other == "" {
		return []httpserver.FieldError{{Namespace: typ + "." + field, Field: field, Tag: "required_without"}}
	}
	return nil
}

func bindSchemaPost(w http.ResponseWriter, r *http.Request, p *models.SchemaPost) error {
	ok, err := httpserver.DecodeJSONLimit(w, r, p, MaxSchemaBodyBytes)
	if err != nil || !ok {
		return err
	}
	// SchemaUrl: required_without=SchemaBody,omitempty,url
	errs := requiredWithout("SchemaPost", "SchemaUrl", p.SchemaUrl, p.SchemaBody)
	if errs == nil {
		errs = httpserver.OptionalURL("SchemaPost", "SchemaUrl", p.SchemaUrl)
	}
	// SchemaBody: required_without=SchemaUrl
	errs = append(errs, requiredWithout("SchemaPost", "SchemaBody", p.SchemaBody, p.SchemaUrl)...)
	// OrganisationUri: required,url
	errs = append(errs, httpserver.RequiredURL("SchemaPost", "OrganisationUri", p.OrganisationUri)...)
	return httpserver.ValidationError(httpserver.BodyErrorPrefix, errs)
}

func bindUpdateSchemaInput(w http.ResponseWriter, r *http.Request, p *models.UpdateSchemaInput) error {
	ok, err := httpserver.DecodeJSONLimit(w, r, p, MaxSchemaBodyBytes)
	// Het pad wint van een "id" in de body (Id heeft geen json-tag).
	p.Id = r.PathValue("id")
	if err != nil || !ok {
		return err
	}
	// SchemaUrl: required_without=SchemaBody,omitempty,url
	errs := requiredWithout("UpdateSchemaInput", "SchemaUrl", p.SchemaUrl, p.SchemaBody)
	if errs == nil {
		errs = httpserver.OptionalURL("UpdateSchemaInput", "SchemaUrl", p.SchemaUrl)
	}
	// OrganisationUri: required,url
	errs = append(errs, httpserver.RequiredURL("UpdateSchemaInput", "OrganisationUri", p.OrganisationUri)...)
	return httpserver.ValidationError(httpserver.BodyErrorPrefix, errs)
}

func bindOrganisation(w http.ResponseWriter, r *http.Request, p *models.Organisation) error {
	_, err := httpserver.DecodeJSON(w, r, p)
	return err
}
