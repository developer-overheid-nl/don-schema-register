package schema_client

import (
	"net/http"

	"github.com/developer-overheid-nl/don-register-common/v2/httpserver"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/handler"
)

// openAPIPath is het pad van de OAS: api/openapi.json is het contract
// (design-first) en wordt ongewijzigd geserveerd.
const openAPIPath = "./api/openapi.json"

// NewRouter bouwt de HTTP API op de gedeelde httpserver-router (net/http
// met CORS, API-Version, logging, recovery en problem+json voor 404/405).
// Paden, methodes, statuscodes en headers staan in api/openapi.json;
// TestContract en TestResponsesMatchOpenAPI bewaken dat de implementatie
// daaraan voldoet.
func NewRouter(apiVersion string, controller *handler.SchemaController) *httpserver.Router {
	rt := httpserver.New(apiVersion, httpserver.Options{
		CORS: httpserver.CORSOptions{
			AllowHeaders:  []string{"Origin", "Content-Length", "Content-Type", "Authorization", "API-Version", "X-Api-Key"},
			ExposeHeaders: []string{"API-Version", "Link", "Total-Count", "Total-Pages", "Per-Page", "Current-Page"},
		},
	})

	// Schemas
	rt.Handle(http.MethodGet, "/v1/schemas",
		httpserver.Endpoint(http.StatusOK, httpserver.FromRequest(bindListSchemasParams), controller.ListSchemas))
	rt.Handle(http.MethodGet, "/v1/schemas/filters",
		httpserver.Endpoint(http.StatusOK, httpserver.FromRequest(bindSchemaFiltersParams), controller.ListSchemaFilters))
	rt.Handle(http.MethodGet, "/v1/schemas/{id}",
		httpserver.Endpoint(http.StatusOK, httpserver.FromRequest(bindSchemaParams), controller.RetrieveSchema))
	rt.Handle(http.MethodPut, "/v1/schemas/{id}",
		httpserver.Endpoint(http.StatusOK, bindUpdateSchemaInput, controller.UpdateSchema))
	rt.Handle(http.MethodPost, "/v1/schemas",
		httpserver.Endpoint(http.StatusCreated, bindSchemaPost, controller.CreateSchema))
	// Ruwe schema-inhoud als application/schema+json.
	rt.HandleFunc(http.MethodGet, "/v1/schemas/{id}/schema.json", controller.RetrieveSchemaContent)

	// Organisations
	rt.Handle(http.MethodGet, "/v1/organisations",
		httpserver.Endpoint(http.StatusOK, httpserver.FromRequest(bindListOrganisationsParams), controller.ListOrganisations))
	rt.Handle(http.MethodPost, "/v1/organisations",
		httpserver.Endpoint(http.StatusCreated, bindOrganisation, controller.CreateOrganisation))

	// OAS, ook voor HEAD.
	rt.HandleFunc(http.MethodGet, "/v1/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, openAPIPath)
	})
	rt.AllowHead("/v1/openapi.json")

	return rt
}
