package schema_client_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// oasBaseURL is de productie-server uit api/openapi.json; de paden in de
// contractcases beginnen met /v1.
const oasBaseURL = "https://api.developer.overheid.nl/schema-register"

// knownRequestDeviations zijn requests waarbij de server en api/openapi.json
// het (nog) oneens zijn over geldigheid. Het gedrag is bewust gelijk
// gehouden aan de gin-implementatie; rechttrekken is een vervolgstap.
var knownRequestDeviations = map[string]string{
	// Server is soepeler dan de OAS.
	"schemas filter onbekende dialect":          "enum van dialect wordt niet afgedwongen",
	"filters onbekende dialect":                 "enum van dialect wordt niet afgedwongen",
	"schemas filter lege waarde":                "lege waarde in rootType wordt genegeerd (enum)",
	"schemas filter komma wordt niet gesplitst": "komma in een explode-parameter",
	"schemas perPage 0 is default":              "0 betekent 'niet opgegeven'; OAS zegt minimum 1",
	"schemas page 0 is default":                 "0 betekent 'niet opgegeven'; OAS zegt minimum 1",
	"schemas lege page":                         "lege waarde betekent 'niet opgegeven'",
	"schema aanmaken zonder content-type":       "body wordt zonder Content-Type als JSON gelezen",
	"schema aanmaken als text/plain":            "body wordt bij elk Content-Type als JSON gelezen",
	"schema aanmaken als yaml":                  "tonic accepteert ook YAML",
	"schema bijwerken lege body":                "lege body wordt niet gevalideerd (geeft 403 in plaats van 400)",
	"organisatie aanmaken via TOOI":             "OAS verwijst naar OrganisationSummary (label verplicht); de server haalt het label uit TOOI",
	"organisatie dubbel":                        "idem",
	"organisatie dubbel met spaties":            "idem",
	// Server is strenger dan de OAS.
	"schemas page dubbel":                           "herhaalde scalaire parameter",
	"schemas q dubbel":                              "herhaalde scalaire parameter",
	"filters q dubbel":                              "herhaalde scalaire parameter",
	"schema id ongeldige utf8":                      "id moet geldige UTF-8 zijn; staat niet in de OAS",
	"schema id met NUL":                             "id mag geen NUL bevatten; staat niet in de OAS",
	"schema.json id ongeldige utf8":                 "idem",
	"schema.json id met NUL":                        "idem",
	"schema bijwerken id ongeldige utf8":            "idem",
	"schema aanmaken organisationUri geen url":      "format: uri wordt door de validator niet afgedwongen",
	"schema aanmaken schemaUrl geen url":            "idem",
	"organisatie geen url":                          "idem",
	"schema aanmaken organisatie onbekend bij TOOI": "organisatie moet bekend zijn of in TOOI staan",
	"schema aanmaken organisatie geen TOOI-uri":     "idem",
	"schema aanmaken contact half":                  "OAS vereist alleen contact.name; server ook email en url",
	"schema aanmaken zonder schema":                 "'schemaUrl of schemaBody verplicht' staat alleen in de beschrijving",
	"schema bijwerken zonder schema":                "idem",
	"schema aanmaken schemaUrl 404":                 "inhoud van het schema wordt opgehaald en gevalideerd",
	"schema aanmaken schemaUrl geen json":           "idem",
	"schema aanmaken schemaBody geen json":          "idem",
	"schema aanmaken schemaBody array":              "idem",
	"schema aanmaken schemaBody leeg object":        "idem",
	"schema aanmaken schemaBody spaties":            "idem",
	"schema bijwerken schemaBody geen json":         "idem",
	"schema bijwerken schemaUrl 404":                "idem",
	"schema aanmaken body te groot":                 "maximale bodygrootte van tonic",
	"organisatie lege body":                         "requestBody van createOrganisation is in de OAS niet required",
	// Routering.
	"schema bijwerken filters als id": "OAS kent PUT /schemas/filters niet (literal pad wint); de server ziet 'filters' als id",
}

// knownResponseDeviations zijn responses die niet aan api/openapi.json
// voldoen.
var knownResponseDeviations = map[string]string{
	"schema aanmaken als yaml":               "title ontbreekt als het schema geen title heeft; OAS maakt title verplicht",
	"schema bijwerken id in body genegeerd":  "idem",
	"schema bijwerken verkeerde organisatie": "403 staat niet in de OAS",
	"schema bijwerken zonder eigenaar":       "403 staat niet in de OAS",
	"schema bijwerken lege body":             "403 staat niet in de OAS",
	"organisatie dubbel":                     "409 staat niet in de OAS",
	"organisatie dubbel met spaties":         "409 staat niet in de OAS",
	"schema bijwerken filters als id":        "OAS kent PUT /schemas/filters niet",
}

func loadOASValidator(t *testing.T) validator.Validator {
	t.Helper()
	spec, err := os.ReadFile("../../api/openapi.json")
	require.NoError(t, err)
	doc, err := libopenapi.NewDocument(spec)
	require.NoError(t, err)
	v, errs := validator.NewValidator(doc)
	require.Empty(t, errs)
	return v
}

func loadGolden(t *testing.T) map[string]contractResponse {
	t.Helper()
	raw, err := os.ReadFile(contractGolden)
	require.NoError(t, err)
	var golden map[string]contractResponse
	require.NoError(t, json.Unmarshal(raw, &golden))
	return golden
}

// reachesHandler geeft aan of een case een gedocumenteerde operatie raakt en
// dus tegen de OAS gelegd kan worden.
func reachesHandler(tc contractCase, status int) bool {
	if tc.server != "" || tc.method == http.MethodOptions || tc.headers["Origin"] != "" ||
		strings.HasPrefix(tc.path, "/v1/openapi.json") {
		return false
	}
	switch status {
	case http.StatusOK, http.StatusCreated, http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
	default:
		return false
	}
	// 404's van de router (onbekend pad) raken geen operatie.
	return status != http.StatusNotFound ||
		((tc.method == http.MethodGet || tc.method == http.MethodPut) && schemaIDPath.MatchString(tc.path))
}

var schemaIDPath = regexp.MustCompile(`^/v1/schemas/[^/?]+(/schema\.json)?$`)

func oasRequest(t *testing.T, tc contractCase) *http.Request {
	t.Helper()
	body := strings.ReplaceAll(tc.body, "{bron}", "https://bron.example.org")
	req, err := http.NewRequestWithContext(context.Background(), tc.method, oasBaseURL+tc.path, strings.NewReader(body))
	require.NoError(t, err)
	for k, h := range tc.headers {
		req.Header.Set(k, h)
	}
	return req
}

// TestRequestsMatchOpenAPI controleert per contractcase dat de OAS en de
// server het eens zijn: een request dat volgens api/openapi.json geldig is,
// krijgt geen 400, en een ongeldig request wel.
func TestRequestsMatchOpenAPI(t *testing.T) {
	v := loadOASValidator(t)
	golden := loadGolden(t)

	seen := map[string]bool{}
	for _, tc := range contractCases() {
		status := golden[tc.name].Status
		if !reachesHandler(tc, status) {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			validByOAS, errs := v.ValidateHttpRequest(oasRequest(t, tc))
			acceptedByServer := status != http.StatusBadRequest

			if reason, known := knownRequestDeviations[tc.name]; known {
				seen[tc.name] = true
				assert.NotEqual(t, validByOAS, acceptedByServer, "afwijking is opgelost (%s): haal hem uit knownRequestDeviations", reason)
				return
			}
			assert.Equal(t, validByOAS, acceptedByServer, "OAS geldig=%v, server status=%d: %v", validByOAS, status, validationMessages(errs))
		})
	}
	for name := range knownRequestDeviations {
		assert.True(t, seen[name], "onbekende case in knownRequestDeviations: %s", name)
	}
}

// TestResponsesMatchOpenAPI legt de vastgelegde responses tegen de OAS:
// status, headers en body moeten gedocumenteerd zijn.
func TestResponsesMatchOpenAPI(t *testing.T) {
	v := loadOASValidator(t)
	golden := loadGolden(t)
	fill := strings.NewReplacer("<shortid>", "a2amj_gDg", "<now>", "2026-01-02T03:04:05Z", "<host>", "api.example.org", "<bron>", "bron.example.org")

	seen := map[string]bool{}
	for _, tc := range contractCases() {
		resp := golden[tc.name]
		if !reachesHandler(tc, resp.Status) {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			req := oasRequest(t, tc)
			res := &http.Response{
				StatusCode: resp.Status,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader(fill.Replace(resp.Body))),
				Request:    req,
			}
			for k, vs := range resp.Headers {
				for _, h := range vs {
					res.Header.Add(k, fill.Replace(h))
				}
			}
			valid, errs := v.ValidateHttpResponse(req, res)

			if reason, known := knownResponseDeviations[tc.name]; known {
				seen[tc.name] = true
				assert.False(t, valid, "afwijking is opgelost (%s): haal hem uit knownResponseDeviations", reason)
				return
			}
			assert.True(t, valid, "response wijkt af van de OAS: %v", validationMessages(errs))
		})
	}
	for name := range knownResponseDeviations {
		assert.True(t, seen[name], "onbekende case in knownResponseDeviations: %s", name)
	}
}

func validationMessages(errs any) []string {
	raw, _ := json.Marshal(errs)
	var list []struct {
		Message string `json:"message"`
		Reason  string `json:"reason"`
	}
	_ = json.Unmarshal(raw, &list)
	out := make([]string, 0, len(list))
	for _, e := range list {
		out = append(out, e.Message+": "+e.Reason)
	}
	return out
}
