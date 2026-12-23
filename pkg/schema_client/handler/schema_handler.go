package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/developer-overheid-nl/don-register-common/v2/httpserver"
	commonpagination "github.com/developer-overheid-nl/don-register-common/v2/pagination"
	problem "github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/helpers/problem"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/helpers/util"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/models"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/services"
)

// SchemaController binds HTTP requests to the SchemaController
type SchemaController struct {
	Service *services.SchemaService
}

// NewSchemaController creates a new controller
func NewSchemaController(s *services.SchemaService) *SchemaController {
	return &SchemaController{Service: s}
}

// ListSchemas handles GET /schemas
func (c *SchemaController) ListSchemas(w http.ResponseWriter, r *http.Request, p *models.ListSchemasParams) ([]models.SchemaSummary, error) {
	p.Page, p.PerPage = normalizePagination(p.Page, p.PerPage)
	dtos, pagination, err := c.Service.ListSchemas(r.Context(), p)
	if err != nil {
		return nil, err
	}
	util.SetPaginationHeaders(r, w.Header().Set, pagination)

	return dtos, nil
}

// RetrieveSchema handles GET /schemas/:id
func (c *SchemaController) RetrieveSchema(_ http.ResponseWriter, r *http.Request, params *models.SchemaParams) (*models.SchemaDetail, error) {
	schema, err := c.Service.RetrieveSchema(r.Context(), params.Id)
	if err != nil {
		return nil, err
	}
	if schema == nil {
		return nil, problem.NewNotFound("Resource does not exist")
	}
	return schema, nil
}

// RetrieveSchemaContent handles GET /schemas/:id/schema.json and serves the
// raw stored JSON Schema with the application/schema+json content type. This
// is a plain handler (not an httpserver.Endpoint) so it can control the
// response body and content type directly.
func (c *SchemaController) RetrieveSchemaContent(w http.ResponseWriter, r *http.Request) {
	schema, err := c.Service.RetrieveSchemaModel(r.Context(), r.PathValue("id"))
	if err != nil {
		var p problem.ProblemJSON
		if errors.As(err, &p) {
			httpserver.WriteProblem(w, p)
			return
		}
		httpserver.WriteProblem(w, problem.NewInternalServerError(err.Error()))
		return
	}
	if schema == nil || len(schema.Content) == 0 {
		httpserver.WriteProblem(w, problem.NewNotFound("Resource does not exist"))
		return
	}
	payload, err := json.MarshalIndent(schema.Content, "", "  ")
	if err != nil {
		httpserver.WriteProblem(w, problem.NewInternalServerError("kan schema niet serialiseren: "+err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/schema+json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

// CreateSchema handles POST /schemas
func (c *SchemaController) CreateSchema(_ http.ResponseWriter, _ *http.Request, body *models.SchemaPost) (*models.SchemaSummary, error) {
	created, err := c.Service.CreateSchemaFromInput(*body)
	if err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateSchema handles PUT /schemas/:id
func (c *SchemaController) UpdateSchema(_ http.ResponseWriter, r *http.Request, body *models.UpdateSchemaInput) (*models.SchemaSummary, error) {
	updated, err := c.Service.UpdateSchemaFromInput(r.Context(), body)
	if errors.Is(err, services.ErrNeedsPost) {
		return nil, problem.NewNotFound(fmt.Sprintf("'%s' moet als nieuw schema geregistreerd worden via POST", body.SchemaUrl))
	}
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// ListSchemaFilters handles GET /schemas/filters
func (c *SchemaController) ListSchemaFilters(_ http.ResponseWriter, r *http.Request, p *models.SchemaFiltersParams) ([]models.FilterGroup, error) {
	return c.Service.GetSchemaFilters(r.Context(), p)
}

// ListOrganisations handles GET /organisations
func (c *SchemaController) ListOrganisations(w http.ResponseWriter, r *http.Request, p *models.ListOrganisationsParams) ([]models.OrganisationSummary, error) {
	p.Page, p.PerPage = normalizePagination(p.Page, p.PerPage)
	p.PerPage = 100
	orgs, pagination, err := c.Service.ListOrganisations(r.Context(), p)
	if err != nil {
		return nil, err
	}
	util.SetPaginationHeaders(r, w.Header().Set, pagination)

	return orgs, nil
}

// CreateOrganisation handles POST /organisations
func (c *SchemaController) CreateOrganisation(_ http.ResponseWriter, r *http.Request, body *models.Organisation) (*models.Organisation, error) {
	created, err := c.Service.CreateOrganisation(r.Context(), body)
	if err != nil {
		return nil, err
	}
	return created, nil
}

func normalizePagination(page, perPage int) (int, int) {
	return commonpagination.Normalize(page, perPage, 20, 100)
}
