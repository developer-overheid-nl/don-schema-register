package schema_client_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/developer-overheid-nl/don-schema-register/pkg/schema_client"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/handler"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/helpers/httpclient"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/models"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/schemas"
	"github.com/developer-overheid-nl/don-schema-register/pkg/schema_client/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Met -update-contract worden de verwachte responses opnieuw vastgelegd.
var updateContract = flag.Bool("update-contract", false, "leg testdata/contract.golden.json opnieuw vast")

const contractGolden = "testdata/contract.golden.json"

const (
	contractOrg      = "https://identifier.overheid.nl/tooi/id/oorg/oorg10103" // staat in de database
	contractNewOrg   = "https://identifier.overheid.nl/tooi/id/oorg/oorg10000" // alleen bekend bij TOOI
	contractNoTOOI   = "https://identifier.overheid.nl/tooi/id/oorg/oorg99999" // TOOI geeft 404
	contractOtherOrg = "https://example.org/organisaties/ander"                // geen TOOI-uri
)

// contractSeedIDs zijn de vaste ids in de testdatabase; alle andere ids van
// 9 tekens in een response zijn door shortid gemaakt en worden genormaliseerd.
var contractSeedIDs = map[string]bool{"schema-object": true, "schema-number": true, "schema-sourcemeta": true, "schema-leeg": true}

// contractResponse is wat een client van de API ziet: status, alle headers
// en de body, met dynamische waarden (ids, tijden, hosts) genormaliseerd.
type contractResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

type contractCase struct {
	name    string
	method  string
	path    string
	headers map[string]string
	// body mag {bron} bevatten: de URL van een testserver met schemas.
	body string
	// server bepaalt de opzet: "" (gevulde database), "panic" (controller
	// zonder service) of "dbdown" (gesloten database).
	server string
}

func contractCases() []contractCase {
	origin := map[string]string{"Origin": "https://developer.overheid.nl"}
	preflight := map[string]string{
		"Origin":                         "https://developer.overheid.nl",
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "content-type,authorization",
	}
	jsonCT := map[string]string{"Content-Type": "application/json"}
	contact := `"contact":{"name":"Team","email":"team@example.org","url":"https://example.org"}`
	adres := `"schemaBody":"{\"$schema\":\"https://json-schema.org/draft/2020-12/schema\",\"title\":\"Adres\",\"description\":\"Een adres <&>\",\"type\":\"object\"}"`
	post := func(name, body string) contractCase {
		return contractCase{name: name, method: "POST", path: "/v1/schemas", headers: jsonCT, body: body}
	}
	put := func(name, id, body string) contractCase {
		return contractCase{name: name, method: "PUT", path: "/v1/schemas/" + id, headers: jsonCT, body: body}
	}

	return []contractCase{
		// GET /v1/schemas
		{name: "schemas lijst", method: "GET", path: "/v1/schemas"},
		{name: "schemas paginering", method: "GET", path: "/v1/schemas?perPage=1"},
		{name: "schemas pagina 2", method: "GET", path: "/v1/schemas?page=2&perPage=1"},
		{name: "schemas pagina voorbij einde", method: "GET", path: "/v1/schemas?page=9&perPage=1"},
		{name: "schemas link met https", method: "GET", path: "/v1/schemas?perPage=1&q=e", headers: map[string]string{"Forwarded-Proto": "https"}},
		{name: "schemas link met x-forwarded-proto", method: "GET", path: "/v1/schemas?perPage=1", headers: map[string]string{"X-Forwarded-Proto": "https"}},
		{name: "schemas zoeken", method: "GET", path: "/v1/schemas?q=bier"},
		{name: "schemas zoeken hoofdletters", method: "GET", path: "/v1/schemas?q=BIER"},
		{name: "schemas zoeken op beschrijving", method: "GET", path: "/v1/schemas?q=percentage"},
		{name: "schemas zoeken zonder resultaat", method: "GET", path: "/v1/schemas?q=bestaat-niet"},
		{name: "schemas zoeken lege q", method: "GET", path: "/v1/schemas?q="},
		{name: "schemas zoeken spaties", method: "GET", path: "/v1/schemas?q=%20%20"},
		{name: "schemas zoeken procentteken", method: "GET", path: "/v1/schemas?q=%25"},
		{name: "schemas zoeken underscore", method: "GET", path: "/v1/schemas?q=_"},
		{name: "schemas filter dialect", method: "GET", path: "/v1/schemas?dialect=oas-3.1"},
		{name: "schemas filter rootType herhaald", method: "GET", path: "/v1/schemas?rootType=object&rootType=number"},
		{name: "schemas filter onbekende dialect", method: "GET", path: "/v1/schemas?dialect=onbekend"},
		{name: "schemas filter komma wordt niet gesplitst", method: "GET", path: "/v1/schemas?dialect=2020-12,oas-3.1"},
		{name: "schemas filter lege waarde", method: "GET", path: "/v1/schemas?rootType=&rootType=object"},
		{name: "schemas filter en zoekterm", method: "GET", path: "/v1/schemas?q=bier&rootType=object&dialect=2020-12"},
		{name: "schemas organisation wordt genegeerd", method: "GET", path: "/v1/schemas?organisation=" + contractOtherOrg},
		{name: "schemas sourceMetaRoot is geen filter", method: "GET", path: "/v1/schemas?sourceMetaRoot=api-register"},
		{name: "schemas onbekende parameter", method: "GET", path: "/v1/schemas?foo=bar"},
		{name: "schemas perPage 0 is default", method: "GET", path: "/v1/schemas?perPage=0"},
		{name: "schemas page 0 is default", method: "GET", path: "/v1/schemas?page=0"},
		{name: "schemas lege page", method: "GET", path: "/v1/schemas?page="},
		{name: "schemas page met plusteken", method: "GET", path: "/v1/schemas?page=%2B1"},
		{name: "schemas perPage 100", method: "GET", path: "/v1/schemas?perPage=100"},
		{name: "schemas perPage 101", method: "GET", path: "/v1/schemas?perPage=101"},
		{name: "schemas perPage te groot", method: "GET", path: "/v1/schemas?perPage=1000"},
		{name: "schemas perPage negatief", method: "GET", path: "/v1/schemas?perPage=-1"},
		{name: "schemas page negatief", method: "GET", path: "/v1/schemas?page=-1"},
		{name: "schemas page negatief en perPage te groot", method: "GET", path: "/v1/schemas?page=-1&perPage=101"},
		{name: "schemas page geen getal", method: "GET", path: "/v1/schemas?page=abc"},
		{name: "schemas perPage geen getal", method: "GET", path: "/v1/schemas?perPage=1.5"},
		{name: "schemas page buiten bereik", method: "GET", path: "/v1/schemas?page=99999999999999999999"},
		{name: "schemas page dubbel", method: "GET", path: "/v1/schemas?page=1&page=2"},
		{name: "schemas q dubbel", method: "GET", path: "/v1/schemas?q=a&q=b"},
		{name: "schemas met api key", method: "GET", path: "/v1/schemas", headers: map[string]string{"X-Api-Key": "geheim"}},
		{name: "schemas met bearer token", method: "GET", path: "/v1/schemas", headers: map[string]string{"Authorization": "Bearer ongeldig"}},

		// GET /v1/schemas/filters
		{name: "filters", method: "GET", path: "/v1/schemas/filters"},
		{name: "filters met dialect", method: "GET", path: "/v1/schemas/filters?dialect=oas-3.1"},
		{name: "filters met rootType", method: "GET", path: "/v1/schemas/filters?rootType=object"},
		{name: "filters met zoekterm", method: "GET", path: "/v1/schemas/filters?q=bier"},
		{name: "filters zonder resultaten", method: "GET", path: "/v1/schemas/filters?q=bestaat-niet"},
		{name: "filters onbekende dialect", method: "GET", path: "/v1/schemas/filters?dialect=onbekend"},
		{name: "filters negeert page", method: "GET", path: "/v1/schemas/filters?page=abc"},
		{name: "filters q dubbel", method: "GET", path: "/v1/schemas/filters?q=a&q=b"},
		{name: "filters slash", method: "GET", path: "/v1/schemas/filters/"},

		// GET /v1/schemas/{id}
		{name: "schema", method: "GET", path: "/v1/schemas/schema-object"},
		{name: "schema sourcemeta", method: "GET", path: "/v1/schemas/schema-sourcemeta"},
		{name: "schema zonder inhoud", method: "GET", path: "/v1/schemas/schema-leeg"},
		{name: "schema onbekend", method: "GET", path: "/v1/schemas/bestaat-niet"},
		{name: "schema id ongeldige utf8", method: "GET", path: "/v1/schemas/%FF"},
		{name: "schema id met NUL", method: "GET", path: "/v1/schemas/a%00b"},
		{name: "schema id met spatie", method: "GET", path: "/v1/schemas/a%20b"},
		{name: "schema id met encoded slash", method: "GET", path: "/v1/schemas/schema%2Fobject"},
		{name: "schema id met unicode", method: "GET", path: "/v1/schemas/%C3%A9"},
		{name: "schema id met puntkomma", method: "GET", path: "/v1/schemas/schema-object;x"},
		{name: "schema met api key", method: "GET", path: "/v1/schemas/schema-object", headers: map[string]string{"X-Api-Key": "geheim"}},

		// GET /v1/schemas/{id}/schema.json
		{name: "schema.json", method: "GET", path: "/v1/schemas/schema-object/schema.json"},
		{name: "schema.json sourcemeta", method: "GET", path: "/v1/schemas/schema-sourcemeta/schema.json"},
		{name: "schema.json zonder inhoud", method: "GET", path: "/v1/schemas/schema-leeg/schema.json"},
		{name: "schema.json onbekend", method: "GET", path: "/v1/schemas/bestaat-niet/schema.json"},
		{name: "schema.json id ongeldige utf8", method: "GET", path: "/v1/schemas/%FF/schema.json"},
		{name: "schema.json id met NUL", method: "GET", path: "/v1/schemas/a%00b/schema.json"},
		{name: "schema.json HEAD", method: "HEAD", path: "/v1/schemas/schema-object/schema.json"},
		{name: "schema.json met Accept", method: "GET", path: "/v1/schemas/schema-object/schema.json", headers: map[string]string{"Accept": "text/html"}},
		{name: "schema.json filters", method: "GET", path: "/v1/schemas/filters/schema.json"},

		// POST /v1/schemas
		post("schema aanmaken met schemaBody", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken met schemaUrl", `{"schemaUrl":"{bron}/adres.json","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken met schemaUrl en schemaBody", `{"schemaUrl":"{bron}/adres.json",`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken met eigen id", `{"id":"mijn-id",`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken met bestaand id", `{"id":"schema-number",`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken nieuwe organisatie via TOOI", `{`+adres+`,"organisationUri":"`+contractNewOrg+`",`+contact+`}`),
		post("schema aanmaken organisatie onbekend bij TOOI", `{`+adres+`,"organisationUri":"`+contractNoTOOI+`",`+contact+`}`),
		post("schema aanmaken organisatie geen TOOI-uri", `{`+adres+`,"organisationUri":"`+contractOtherOrg+`",`+contact+`}`),
		post("schema aanmaken organisationUri geen url", `{`+adres+`,"organisationUri":"geen-url",`+contact+`}`),
		post("schema aanmaken zonder organisationUri", `{`+adres+`,`+contact+`}`),
		post("schema aanmaken zonder contact", `{`+adres+`,"organisationUri":"`+contractOrg+`"}`),
		post("schema aanmaken contact half", `{`+adres+`,"organisationUri":"`+contractOrg+`","contact":{"name":"Team"}}`),
		post("schema aanmaken zonder schema", `{"organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken schemaUrl geen url", `{"schemaUrl":"geen-url","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken schemaUrl 404", `{"schemaUrl":"{bron}/bestaat-niet.json","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken schemaUrl geen json", `{"schemaUrl":"{bron}/kapot.json","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken schemaBody geen json", `{"schemaBody":"{kapot","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken schemaBody array", `{"schemaBody":"[]","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken schemaBody leeg object", `{"schemaBody":"{}","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken schemaBody spaties", `{"schemaBody":"   ","organisationUri":"`+contractOrg+`",`+contact+`}`),
		post("schema aanmaken met onbekende velden", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`,"foo":1}`),
		post("schema aanmaken leeg object", `{}`),
		post("schema aanmaken lege body", ``),
		post("schema aanmaken ongeldige json", `{"schemaBody":`),
		post("schema aanmaken verkeerd json-type", `{"schemaBody":5}`),
		post("schema aanmaken json array", `[]`),
		// Schema-bodies mogen tot api.MaxSchemaBodyBytes (10 MiB) groot zijn.
		post("schema aanmaken body 1 MiB", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`,"x":"`+strings.Repeat("a", 1<<20)+`"}`),
		post("schema aanmaken body te groot", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`,"x":"`+strings.Repeat("a", int(api.MaxSchemaBodyBytes))+`"}`),
		{name: "schema aanmaken zonder content-type", method: "POST", path: "/v1/schemas",
			body: `{` + adres + `,"organisationUri":"` + contractOrg + `",` + contact + `}`},
		{name: "schema aanmaken als text/plain", method: "POST", path: "/v1/schemas", headers: map[string]string{"Content-Type": "text/plain"},
			body: `{` + adres + `,"organisationUri":"` + contractOrg + `",` + contact + `}`},
		{name: "schema aanmaken als yaml", method: "POST", path: "/v1/schemas", headers: map[string]string{"Content-Type": "application/x-yaml"},
			body: "schemaBody: '{\"type\":\"object\"}'\norganisationUri: " + contractOrg + "\ncontact: {name: Team, email: team@example.org, url: https://example.org}\n"},

		// PUT /v1/schemas/{id}
		put("schema bijwerken", "schema-object", `{"schemaBody":"{\"$schema\":\"https://json-schema.org/draft/2020-12/schema\",\"title\":\"Bier v2\",\"type\":\"object\"}","organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken via schemaUrl", "schema-object", `{"schemaUrl":"{bron}/adres.json","organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken id in body genegeerd", "schema-object", `{"id":"ander-id","schemaBody":"{\"type\":\"string\"}","organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken verkeerde organisatie", "schema-object", `{`+adres+`,"organisationUri":"`+contractOtherOrg+`",`+contact+`}`),
		put("schema bijwerken zonder eigenaar", "schema-sourcemeta", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken onbekend", "bestaat-niet", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken onbekend met schemaUrl", "bestaat-niet", `{"schemaUrl":"{bron}/adres.json","organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken id ongeldige utf8", "%FF", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken filters als id", "filters", `{`+adres+`,"organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken zonder contact", "schema-object", `{`+adres+`,"organisationUri":"`+contractOrg+`"}`),
		put("schema bijwerken zonder schema", "schema-object", `{"organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken alleen schemaBody", "schema-object", `{`+adres+`}`),
		put("schema bijwerken schemaBody geen json", "schema-object", `{"schemaBody":"{kapot","organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken schemaUrl 404", "schema-object", `{"schemaUrl":"{bron}/bestaat-niet.json","organisationUri":"`+contractOrg+`",`+contact+`}`),
		put("schema bijwerken leeg object", "schema-object", `{}`),
		put("schema bijwerken lege body", "schema-object", ``),
		put("schema bijwerken ongeldige json", "schema-object", `{"schemaBody":`),
		put("schema bijwerken json array", "schema-object", `[]`),

		// /v1/organisations
		{name: "organisaties", method: "GET", path: "/v1/organisations"},
		{name: "organisaties perPage wordt genegeerd", method: "GET", path: "/v1/organisations?perPage=1"},
		{name: "organisaties pagina 2", method: "GET", path: "/v1/organisations?page=2"},
		{name: "organisaties perPage 101", method: "GET", path: "/v1/organisations?perPage=101"},
		{name: "organisaties perPage negatief", method: "GET", path: "/v1/organisations?perPage=-1"},
		{name: "organisaties page geen getal", method: "GET", path: "/v1/organisations?page=x"},
		{name: "organisaties organisation filter", method: "GET", path: "/v1/organisations?organisation=" + contractOrg},
		{name: "organisatie aanmaken via TOOI", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractNewOrg + `"}`},
		{name: "organisatie aanmaken label overschreven door TOOI", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractNewOrg + `","label":"Eigen label"}`},
		{name: "organisatie aanmaken met label", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractOtherOrg + `","label":"  Ander  "}`},
		{name: "organisatie aanmaken zonder label", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractOtherOrg + `"}`},
		{name: "organisatie aanmaken onbekend bij TOOI", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractNoTOOI + `"}`},
		{name: "organisatie dubbel", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractOrg + `"}`},
		{name: "organisatie dubbel met spaties", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":" ` + contractOrg + ` "}`},
		{name: "organisatie geen url", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"geen-url","label":"x"}`},
		{name: "organisatie leeg object", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{}`},
		{name: "organisatie lege body", method: "POST", path: "/v1/organisations", headers: jsonCT},
		{name: "organisatie ongeldige json", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":`},
		{name: "organisatie verkeerd json-type", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":5}`},
		{name: "organisatie met onbekende velden", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractOtherOrg + `","label":"Ander","foo":1}`},

		// OAS
		{name: "openapi.json", method: "GET", path: "/v1/openapi.json"},
		{name: "openapi.json HEAD", method: "HEAD", path: "/v1/openapi.json"},
		{name: "openapi.json POST", method: "POST", path: "/v1/openapi.json"},
		{name: "openapi.json met query", method: "GET", path: "/v1/openapi.json?x=1"},
		{name: "openapi.json slash", method: "GET", path: "/v1/openapi.json/"},
		{name: "openapi.yaml", method: "GET", path: "/v1/openapi.yaml"},

		// Routering: 404, 405, trailing slashes en paden die er niet zijn
		{name: "root", method: "GET", path: "/"},
		{name: "v1", method: "GET", path: "/v1"},
		{name: "v1 slash", method: "GET", path: "/v1/"},
		{name: "health", method: "GET", path: "/health"},
		{name: "v1 health", method: "GET", path: "/v1/health"},
		{name: "frontend pad schemas", method: "GET", path: "/schemas"},
		{name: "frontend pad schema", method: "GET", path: "/schemas/schema-object"},
		{name: "onbekend pad", method: "GET", path: "/v1/apis"},
		{name: "organisatie op id", method: "GET", path: "/v1/organisations/x"},
		{name: "hoofdletters", method: "GET", path: "/V1/schemas"},
		{name: "dubbele slash", method: "GET", path: "/v1//schemas"},
		{name: "DELETE schemas", method: "DELETE", path: "/v1/schemas"},
		{name: "DELETE schema", method: "DELETE", path: "/v1/schemas/schema-object"},
		{name: "PATCH schemas", method: "PATCH", path: "/v1/schemas"},
		{name: "PATCH schema", method: "PATCH", path: "/v1/schemas/schema-object"},
		{name: "PUT schemas", method: "PUT", path: "/v1/schemas", headers: jsonCT, body: `{}`},
		{name: "POST schema", method: "POST", path: "/v1/schemas/schema-object", headers: jsonCT, body: `{}`},
		{name: "POST filters", method: "POST", path: "/v1/schemas/filters", headers: jsonCT, body: `{}`},
		{name: "POST schema.json", method: "POST", path: "/v1/schemas/schema-object/schema.json"},
		{name: "DELETE organisations", method: "DELETE", path: "/v1/organisations"},
		{name: "PUT organisations", method: "PUT", path: "/v1/organisations"},
		{name: "HEAD schemas", method: "HEAD", path: "/v1/schemas"},
		{name: "PATCH onbekend pad", method: "PATCH", path: "/v1/apis"},
		{name: "GET schemas slash", method: "GET", path: "/v1/schemas/"},
		{name: "GET schemas slash met query", method: "GET", path: "/v1/schemas/?q=bier"},
		{name: "GET schema slash", method: "GET", path: "/v1/schemas/schema-object/"},
		{name: "GET schema.json slash", method: "GET", path: "/v1/schemas/schema-object/schema.json/"},
		{name: "GET organisations slash", method: "GET", path: "/v1/organisations/"},
		{name: "POST schemas slash", method: "POST", path: "/v1/schemas/", headers: jsonCT, body: `{}`},
		{name: "POST organisations slash", method: "POST", path: "/v1/organisations/", headers: jsonCT, body: `{}`},
		{name: "DELETE schemas slash", method: "DELETE", path: "/v1/schemas/"},
		{name: "HEAD schemas slash", method: "HEAD", path: "/v1/schemas/"},
		{name: "schema subpad onbekend", method: "GET", path: "/v1/schemas/schema-object/content"},

		// CORS
		{name: "cors GET", method: "GET", path: "/v1/schemas", headers: origin},
		{name: "cors GET same origin", method: "GET", path: "/v1/schemas", headers: map[string]string{"Origin": "http://{host}"}},
		{name: "cors 404", method: "GET", path: "/v1/apis", headers: origin},
		{name: "cors 405", method: "DELETE", path: "/v1/schemas", headers: origin},
		{name: "cors 400", method: "GET", path: "/v1/schemas?page=abc", headers: origin},
		{name: "cors POST", method: "POST", path: "/v1/organisations", headers: map[string]string{"Origin": "https://developer.overheid.nl", "Content-Type": "application/json"}, body: `{"uri":"` + contractNewOrg + `"}`},
		{name: "cors schema.json", method: "GET", path: "/v1/schemas/schema-object/schema.json", headers: origin},
		{name: "cors openapi.json", method: "GET", path: "/v1/openapi.json", headers: origin},
		{name: "cors preflight schemas", method: "OPTIONS", path: "/v1/schemas", headers: preflight},
		{name: "cors preflight schema PUT", method: "OPTIONS", path: "/v1/schemas/schema-object", headers: map[string]string{
			"Origin": "https://developer.overheid.nl", "Access-Control-Request-Method": "PUT", "Access-Control-Request-Headers": "content-type,authorization,x-api-key",
		}},
		{name: "cors preflight organisations", method: "OPTIONS", path: "/v1/organisations", headers: preflight},
		{name: "cors preflight onbekend pad", method: "OPTIONS", path: "/v1/apis", headers: preflight},
		{name: "cors preflight niet toegestane header", method: "OPTIONS", path: "/v1/schemas", headers: map[string]string{
			"Origin": "https://developer.overheid.nl", "Access-Control-Request-Method": "GET", "Access-Control-Request-Headers": "x-foo",
		}},
		{name: "cors preflight alleen origin", method: "OPTIONS", path: "/v1/schemas", headers: origin},
		{name: "OPTIONS zonder origin", method: "OPTIONS", path: "/v1/schemas"},
		{name: "OPTIONS zonder origin onbekend pad", method: "OPTIONS", path: "/v1/apis"},

		// Fouten in de server
		{name: "panic", method: "GET", path: "/v1/schemas", server: "panic"},
		{name: "panic met origin", method: "GET", path: "/v1/schemas/x", headers: origin, server: "panic"},
		{name: "panic schema.json", method: "GET", path: "/v1/schemas/x/schema.json", server: "panic"},
		{name: "panic POST", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractOtherOrg + `","label":"x"}`, server: "panic"},
		{name: "database weg", method: "GET", path: "/v1/schemas", server: "dbdown"},
		{name: "database weg filters", method: "GET", path: "/v1/schemas/filters", server: "dbdown"},
		{name: "database weg schema", method: "GET", path: "/v1/schemas/schema-object", server: "dbdown"},
		{name: "database weg schema.json", method: "GET", path: "/v1/schemas/schema-object/schema.json", server: "dbdown"},
		{name: "database weg organisaties", method: "GET", path: "/v1/organisations", server: "dbdown"},
		{name: "database weg POST organisatie", method: "POST", path: "/v1/organisations", headers: jsonCT, body: `{"uri":"` + contractOtherOrg + `","label":"x"}`, server: "dbdown"},
		{name: "database weg POST schema", method: "POST", path: "/v1/schemas", headers: jsonCT, body: `{` + adres + `,"organisationUri":"` + contractOrg + `",` + contact + `}`, server: "dbdown"},
		{name: "database weg PUT schema", method: "PUT", path: "/v1/schemas/schema-object", headers: jsonCT, body: `{` + adres + `,"organisationUri":"` + contractOrg + `",` + contact + `}`, server: "dbdown"},
	}
}

// TestContract legt per route het zichtbare gedrag van de API vast: status,
// headers en body, ook voor foutgevallen, CORS en routering. De verwachte
// responses staan in testdata/contract.golden.json.
func TestContract(t *testing.T) {
	// De OAS wordt relatief aan de werkmap geserveerd, net als in de container.
	t.Chdir("../..")
	golden := "pkg/schema_client/" + contractGolden
	t.Setenv("ENABLE_TYPESENSE", "false")
	stubTOOI(t)
	bron := schemaSource(t)

	want := map[string]contractResponse{}
	if !*updateContract {
		raw, err := os.ReadFile(golden)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &want))
	}

	got := map[string]contractResponse{}
	for _, tc := range contractCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, dup := got[tc.name]
			require.False(t, dup, "dubbele case %q", tc.name)
			resp := runContractCase(t, tc, bron)
			got[tc.name] = resp
			if *updateContract {
				return
			}
			exp, ok := want[tc.name]
			require.True(t, ok, "geen vastgelegde response voor %q", tc.name)
			assert.Equal(t, exp, resp)
		})
	}

	if *updateContract {
		raw, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(golden, append(raw, '\n'), 0o600))
		return
	}
	assert.Len(t, got, len(want), "vastgelegde cases die niet meer bestaan")
}

func runContractCase(t *testing.T, tc contractCase, bron string) contractResponse {
	t.Helper()
	router := contractServer(t, tc.server)
	srv := httptest.NewServer(router)
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	bronHost := strings.TrimPrefix(bron, "http://")

	var body io.Reader
	if tc.body != "" {
		body = strings.NewReader(strings.ReplaceAll(tc.body, "{bron}", bron))
	}
	req, err := http.NewRequestWithContext(context.Background(), tc.method, srv.URL+tc.path, body)
	require.NoError(t, err)
	for k, v := range tc.headers {
		req.Header.Set(k, strings.ReplaceAll(v, "{host}", host))
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	require.NoError(t, err)

	// Ids die shortid net heeft gemaakt.
	var generated []string
	for _, m := range idRe.FindAllStringSubmatch(string(raw), -1) {
		if !contractSeedIDs[m[1]] {
			generated = append(generated, m[1])
		}
	}
	normalize := func(s string) string {
		s = strings.ReplaceAll(s, host, "<host>")
		s = strings.ReplaceAll(s, bronHost, "<bron>")
		for _, id := range generated {
			s = strings.ReplaceAll(s, id, "<shortid>")
		}
		// Alleen tijden van "nu" (aangemaakt of bijgewerkt in deze case);
		// de vaste tijden uit de testdata blijven zichtbaar.
		return timeRe.ReplaceAllStringFunc(s, func(v string) string {
			ts, err := time.Parse(time.RFC3339Nano, v)
			if err == nil && time.Since(ts).Abs() < time.Hour {
				return "<now>"
			}
			return v
		})
	}

	headers := map[string][]string{}
	for k, vs := range res.Header {
		switch k {
		case "Date", "Last-Modified":
			vs = []string{"<time>"}
		case "Content-Length":
			// Varieert met de lengte van tijdstempels; de body zelf wordt
			// wel exact vergeleken.
			vs = []string{"<length>"}
		}
		out := make([]string, len(vs))
		for i, v := range vs {
			out[i] = normalize(v)
		}
		sort.Strings(out)
		headers[k] = out
	}

	b := normalize(string(raw))
	if strings.HasPrefix(tc.path, "/v1/openapi.json") && res.StatusCode == http.StatusOK && len(raw) > 0 {
		served, err := os.ReadFile("api/openapi.json")
		require.NoError(t, err)
		require.Equal(t, string(served), string(raw), "geserveerde OAS wijkt af van api/openapi.json")
		sum := sha256.Sum256(raw)
		b = "sha256:" + hex.EncodeToString(sum[:])
	}
	return contractResponse{Status: res.StatusCode, Headers: headers, Body: b}
}

var (
	idRe   = regexp.MustCompile(`"id":"([0-9A-Za-z_-]{9})"`)
	timeRe = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`)
	dbSeq  atomic.Int64
)

// contractServer bouwt de API met een gevulde database.
func contractServer(t *testing.T, kind string) http.Handler {
	t.Helper()
	if kind == "panic" {
		// Zonder service raakt elke handler een nil pointer.
		return api.NewRouter("1.0.0", handler.NewSchemaController(nil))
	}

	dsn := fmt.Sprintf("file:contract%d?mode=memory&cache=shared", dbSeq.Add(1))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&models.Organisation{}, &models.Schema{}))

	repo := schemas.NewSchemasRepository(db)
	seedContractDB(t, repo)
	router := api.NewRouter("1.0.0", handler.NewSchemaController(services.NewSchemaService(repo)))
	if kind == "dbdown" {
		require.NoError(t, sqlDB.Close())
	}
	return router
}

func seedContractDB(t *testing.T, repo schemas.SchemasRepository) {
	t.Helper()
	ctx := context.Background()
	org := contractOrg
	require.NoError(t, repo.SaveOrganisatie(&models.Organisation{Uri: org, Label: "Geonovum"}))
	require.NoError(t, repo.SaveOrganisatie(&models.Organisation{Uri: "https://example.org/organisaties/leeg", Label: "Zonder schemas"}))

	created := time.Date(2024, 5, 10, 12, 0, 0, 0, time.UTC)
	for _, s := range []*models.Schema{
		{
			Id: "schema-object", Title: "Bier", Description: "Het bier <&> dat een brouwerij produceert",
			Dialect: "2020-12", RootType: "object", Collection: "demo",
			ContactName: "Team", ContactEmail: "team@example.org", ContactUrl: "https://example.org",
			OrganisationID: &org, SchemaUrl: "https://example.org/schemas/bier.schema.json",
			Content: map[string]any{
				"$schema": "https://json-schema.org/draft/2020-12/schema", "title": "Bier", "type": "object",
				"properties": map[string]any{"naam": map[string]any{"type": "string", "description": "<b>&</b>"}},
			},
			Hash: "hash-object", CreatedAt: created, LastCrawledAt: created,
		},
		{
			Id: "schema-number", Title: "Percentage", Description: "Een percentage", Dialect: "oas-3.1", RootType: "number",
			OrganisationID: &org,
			Content:        map[string]any{"$schema": "https://spec.openapis.org/oas/3.1/dialect/base", "title": "Percentage", "type": "number"},
			Hash:           "hash-number", CreatedAt: created.Add(24 * time.Hour), LastCrawledAt: created.Add(24 * time.Hour),
		},
		{
			Id: "schema-sourcemeta", Title: "Adres", Dialect: "2020-12", RootType: "unknown",
			SchemaUrl:      "https://static.developer.overheid.nl/schemas/nl/adres.json",
			SourceMetaName: "adres", SourceMetaPath: "nl/adres.json", SourceMetaRoot: "nl",
			SourceMetaBundledUrl: "https://static.developer.overheid.nl/schemas/nl/adres.json?bundle=1",
			SourceMetaIdentifier: "https://schemas.example.org/nl/adres", SourceMetaBytes: 120, SourceMetaBytesBundled: 240,
			SourceMetaBaseDialect: "https://json-schema.org/draft/2020-12/schema", SourceMetaDialect: "https://json-schema.org/draft/2020-12/schema",
			SourceMetaHealth: 80, SourceMetaDependencies: 1,
			SourceMetaHealthIssues: []models.SourceMetaHealthIssue{{Name: "description", Message: "Beschrijving ontbreekt", Pointers: []string{""}}},
			SourceMetaDependencyDetails: []models.SourceMetaDependency{{
				From: "https://schemas.example.org/nl/adres", To: "https://schemas.example.org/nl/postcode", At: "/properties/postcode/$ref",
				FromSchemaId: "schema-sourcemeta", FromSchemaUrl: "schemas/schema-sourcemeta", FromSchemaTitle: "Adres",
			}},
			Content: map[string]any{"$schema": "https://json-schema.org/draft/2020-12/schema", "allOf": []any{map[string]any{"type": "object"}}},
			Hash:    "hash-sourcemeta", CreatedAt: created.Add(48 * time.Hour), LastCrawledAt: created.Add(48 * time.Hour),
		},
		{
			Id: "schema-leeg", Title: "Zonder inhoud", Dialect: "unknown", RootType: "unknown", OrganisationID: &org,
			Hash: "hash-leeg", CreatedAt: created.Add(72 * time.Hour), LastCrawledAt: created.Add(72 * time.Hour),
		},
	} {
		require.NoError(t, repo.SaveSchema(ctx, s))
	}
}

// stubTOOI vervangt de HTTP-client voor TOOI: oorg10103 en oorg10000 zijn
// bekend, al het andere geeft 404.
func stubTOOI(t *testing.T) {
	t.Helper()
	orig := httpclient.HTTPClient
	httpclient.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		labels := map[string]string{contractOrg: "Geonovum", contractNewOrg: "Ministerie van Voorbeelden"}
		uri := r.URL.String()
		label, ok := labels[uri]
		if !ok {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: r}, nil
		}
		graph := fmt.Sprintf(`[{"@graph":[{"@id":%q,"http://www.w3.org/2000/01/rdf-schema#label":[{"@value":%q,"@language":"nl"}]}]}]`, uri, label)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(graph)), Header: http.Header{}, Request: r}, nil
	})}
	t.Cleanup(func() { httpclient.HTTPClient = orig })
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// schemaSource start een server die schemas serveert voor schemaUrl.
func schemaSource(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/adres.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/schema+json")
		_, _ = io.WriteString(w, `{"$schema":"http://json-schema.org/draft-07/schema#","title":"Adres via URL","type":["object","null"]}`)
	})
	mux.HandleFunc("/kapot.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{kapot`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}
