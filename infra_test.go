// Tests for template.yaml and pipeline.yaml. They encode the security rules of
// the brief (S4, S5, S6, S8) and keep routes identical across code, gateway and
// OpenAPI. They run in `make ci` without AWS credentials.
package infra_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"

	"family-hub/internal/family"
	"family-hub/internal/personality"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
	"family-hub/internal/user"
)

type doc = map[string]any

func loadYAML(t *testing.T, path string) doc {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var d doc
	if err := yaml.Unmarshal(raw, &d); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return d
}

var stages = []string{"prod", "stg"}

// resolve evaluates a template for one stage: Fn::If on IsProd picks the stage's
// branch (other conditions take the "true" branch, the most permissive one) and
// ${Stage} inside Fn::Sub is replaced by the stage name.
func resolve(v any, stage string) any {
	switch t := v.(type) {
	case doc:
		if args, ok := t["Fn::If"].([]any); ok && len(t) == 1 && len(args) == 3 {
			if args[0] == "IsProd" && stage != "prod" {
				return resolve(args[2], stage)
			}
			return resolve(args[1], stage)
		}
		out := doc{}
		for k, child := range t {
			if k == "Fn::Sub" {
				if s, ok := child.(string); ok {
					out[k] = strings.ReplaceAll(s, "${Stage}", stage)
					continue
				}
			}
			out[k] = resolve(child, stage)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, child := range t {
			out[i] = resolve(child, stage)
		}
		return out
	}
	return v
}

func loadStage(t *testing.T, path, stage string) doc {
	t.Helper()
	return resolve(loadYAML(t, path), stage).(doc)
}

func resources(d doc, typ string) map[string]doc {
	out := map[string]doc{}
	for name, r := range d["Resources"].(doc) {
		res := r.(doc)
		if res["Type"] == typ {
			out[name] = res
		}
	}
	return out
}

func props(r doc) doc { return r["Properties"].(doc) }

// str renders a scalar or the string inside Fn::Sub / Ref for pattern checks.
func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case doc:
		if s, ok := t["Fn::Sub"].(string); ok {
			return s
		}
		if s, ok := t["Ref"].(string); ok {
			return "Ref:" + s
		}
		if g, ok := t["Fn::GetAtt"].([]any); ok {
			return "GetAtt:" + g[0].(string)
		}
	}
	return ""
}

func list(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{v}
}

// statements returns every identity-policy statement (roles and managed policies).
func statements(d doc) []doc {
	var out []doc
	add := func(pd any) {
		for _, s := range list(pd.(doc)["Statement"]) {
			if m, ok := s.(doc); ok {
				if inner, ok := m["Fn::If"].([]any); ok {
					if m2, ok := inner[1].(doc); ok {
						out = append(out, m2)
					}
					continue
				}
				out = append(out, m)
			}
		}
	}
	for _, r := range resources(d, "AWS::IAM::Role") {
		for _, p := range list(props(r)["Policies"]) {
			add(p.(doc)["PolicyDocument"])
		}
	}
	for _, r := range resources(d, "AWS::IAM::ManagedPolicy") {
		add(props(r)["PolicyDocument"])
	}
	return out
}

// Documented wildcard exceptions (docs/BACKEND_BRIEF.md, "Ngoại lệ S5").
var appWildcards = []*regexp.Regexp{
	regexp.MustCompile(`:log-group:/aws/lambda/family-hub-[a-z-]+:log-stream:\*$`),
	regexp.MustCompile(`:s3:::family-hub-media/(dreams|vocab|soundtext)/\*$`),
}

var pipelineWildcards = append([]*regexp.Regexp{
	regexp.MustCompile(`:log-group:/aws/lambda/family-hub-[a-z-]+:log-stream:\*$`),
	regexp.MustCompile(`:log-group:/aws/lambda/family-hub-\*-stg(:log-stream)?:\*$`),
	regexp.MustCompile(`:log-group:/aws/lambda/family-hub-[a-z-]+:\*$`),
	regexp.MustCompile(`:log-group:/aws/lambda/family-hub-\*-stg$`),
	regexp.MustCompile(`:function:family-hub-\*-stg$`),
	regexp.MustCompile(`^\$\{ArtifactBucket\.Arn\}/family-hub/\*$`),
	regexp.MustCompile(`:role/family-hub-\*-(prod|stg)-role$`),
	regexp.MustCompile(`:table/family-hub-\*-(prod|stg)(/index/gsi1)?$`),
	regexp.MustCompile(`:log-group:\*$`),
	regexp.MustCompile(`::/apis/\*$`),
	regexp.MustCompile(`::/tags/\*$`),
	regexp.MustCompile(`:stack/family-hub-(prod|stg|data)/\*$`),
	regexp.MustCompile(`:parameter/family-hub/(prod|stg)/\*$`),
}, appWildcards...)

func checkLeastPrivilege(t *testing.T, file string, allowed []*regexp.Regexp) {
	t.Helper()
	for _, stage := range stages {
		checkStatements(t, file+"@"+stage, statements(loadStage(t, file, stage)), allowed)
	}
}

func checkStatements(t *testing.T, file string, sts []doc, allowed []*regexp.Regexp) {
	t.Helper()
	if len(sts) == 0 {
		t.Fatalf("%s: no statements found", file)
	}
	for _, s := range sts {
		for _, a := range list(s["Action"]) {
			if strings.Contains(str(a), "*") {
				t.Errorf("%s: wildcard action %q", file, str(a))
			}
		}
		if s["NotAction"] != nil || s["NotResource"] != nil {
			t.Errorf("%s: NotAction/NotResource not allowed", file)
		}
		for _, r := range list(s["Resource"]) {
			res := str(r)
			if res == "" && r != nil {
				continue // Ref/GetAtt maps resolve to exact ARNs
			}
			if !strings.Contains(res, "*") {
				continue
			}
			ok := false
			for _, re := range allowed {
				if re.MatchString(res) {
					ok = true
				}
			}
			if !ok {
				t.Errorf("%s: undocumented wildcard resource %q", file, res)
			}
		}
	}
}

func TestS5_TemplateLeastPrivilege(t *testing.T) {
	checkLeastPrivilege(t, "template.yaml", appWildcards)
}

func TestS5_PipelineLeastPrivilege(t *testing.T) {
	checkLeastPrivilege(t, "pipeline.yaml", pipelineWildcards)
}

// S5: each Lambda has its own role, capped by the permissions boundary.
func TestS5_OneRolePerFunction(t *testing.T) {
	d := loadYAML(t, "template.yaml")
	roles := resources(d, "AWS::IAM::Role")
	used := map[string]string{}
	for name, fn := range resources(d, "AWS::Serverless::Function") {
		role := str(props(fn)["Role"])
		if !strings.HasPrefix(role, "GetAtt:") {
			t.Fatalf("%s must use an explicit role", name)
		}
		roleName := strings.TrimPrefix(role, "GetAtt:")
		if prev, dup := used[roleName]; dup {
			t.Errorf("%s and %s share role %s", name, prev, roleName)
		}
		used[roleName] = name
		r, ok := roles[roleName]
		if !ok {
			t.Fatalf("role %s not found", roleName)
		}
		if str(props(r)["PermissionsBoundary"]) != "Ref:PermissionsBoundaryArn" {
			t.Errorf("%s has no permissions boundary", roleName)
		}
		if props(r)["ManagedPolicyArns"] != nil {
			t.Errorf("%s must not attach managed policies", roleName)
		}
	}
	if len(used) != 4 || len(roles) != 4 {
		t.Fatalf("expected 4 functions with 4 roles, got %d/%d", len(used), len(roles))
	}
}

// sharedTables are used by both stg and prod (Di, 2026-11-23) and live in data.yaml.
var sharedTables = []string{"family-hub-user", "family-hub-user-personality", "family-hub-user-family"}

// S6: on-demand, KMS at rest, PITR, deletion protection, retained, TTL; prefix family-hub-.
func TestS6_Tables(t *testing.T) {
	type spec struct {
		file    string
		needTTL bool
	}
	want := map[string]spec{"family-hub-product-config-${Stage}": {"template.yaml", false}}
	for _, name := range sharedTables {
		want[name] = spec{"data.yaml", true}
	}
	found := 0
	for _, file := range []string{"template.yaml", "data.yaml"} {
		for name, tb := range resources(loadYAML(t, file), "AWS::DynamoDB::Table") {
			found++
			p := props(tb)
			tableName := str(p["TableName"])
			sp, known := want[tableName]
			if !known || sp.file != file {
				t.Errorf("%s/%s: unexpected table %q", file, name, tableName)
				continue
			}
			if p["BillingMode"] != "PAY_PER_REQUEST" {
				t.Errorf("%s: not on-demand", name)
			}
			if sse := p["SSESpecification"].(doc); sse["SSEEnabled"] != true || sse["SSEType"] != "KMS" {
				t.Errorf("%s: SSE KMS missing", name)
			}
			if p["PointInTimeRecoverySpecification"].(doc)["PointInTimeRecoveryEnabled"] != true {
				t.Errorf("%s: PITR missing", name)
			}
			if p["DeletionProtectionEnabled"] != true || tb["DeletionPolicy"] != "Retain" || tb["UpdateReplacePolicy"] != "Retain" {
				t.Errorf("%s: deletion protection/retain missing", name)
			}
			ttl, hasTTL := p["TimeToLiveSpecification"].(doc)
			if sp.needTTL && (!hasTTL || ttl["AttributeName"] != store.AttrExpiresAt || ttl["Enabled"] != true) {
				t.Errorf("%s: TTL on %s missing", name, store.AttrExpiresAt)
			}
		}
	}
	if found != len(want) {
		t.Fatalf("expected %d tables, found %d", len(want), found)
	}
}

// S8: every log group keeps 30 days.
func TestS8_LogRetention30Days(t *testing.T) {
	for _, file := range []string{"template.yaml", "pipeline.yaml"} {
		groups := resources(loadYAML(t, file), "AWS::Logs::LogGroup")
		if len(groups) == 0 {
			t.Fatalf("%s: no log groups", file)
		}
		for name, g := range groups {
			if props(g)["RetentionInDays"] != 30 {
				t.Errorf("%s/%s: retention must be 30", file, name)
			}
		}
	}
	d := loadYAML(t, "template.yaml")
	for name, fn := range resources(d, "AWS::Serverless::Function") {
		if props(fn)["LoggingConfig"] == nil {
			t.Errorf("%s must log to its managed log group", name)
		}
	}
}

// S1/S2/S3: environment variables only carry non-secret references.
func TestS1_EnvironmentHasNoSecrets(t *testing.T) {
	allowed := map[string]bool{"STAGE": true, "LOG_LEVEL": true, "TABLE_NAME": true, "CONFIG_TABLE_NAME": true, "MEDIA_BUCKET": true}
	for name, fn := range resources(loadYAML(t, "template.yaml"), "AWS::Serverless::Function") {
		vars := props(fn)["Environment"].(doc)["Variables"].(doc)
		for k, v := range vars {
			if !allowed[k] || logx.IsSensitiveKey(k) {
				t.Errorf("%s: env %s not allowed", name, k)
			}
			if _, isRef := v.(doc); !isRef && !(k == "TABLE_NAME" && contains(sharedTables, v.(string))) && !(k == "MEDIA_BUCKET" && v == "family-hub-media") {
				t.Errorf("%s: env %s must be a Ref or a shared table name, got %v", name, k, v)
			}
		}
	}
}

// S4: no hardcoded account id or region; no static credentials.
func TestS4_NoHardcodedAccountRegionOrKeys(t *testing.T) {
	account := regexp.MustCompile(`\b\d{12}\b`)
	region := regexp.MustCompile(`\b(ap|us|eu|sa|ca|me|af|il|mx)-(north|south|east|west|central|southeast|northeast)-\d\b`)
	for _, file := range []string{"template.yaml", "data.yaml", "pipeline.yaml", "buildspec.yml"} {
		raw, _ := os.ReadFile(file)
		text := string(raw)
		if account.MatchString(text) {
			t.Errorf("%s: hardcoded account id", file)
		}
		if region.MatchString(text) {
			t.Errorf("%s: hardcoded region", file)
		}
		for _, bad := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AKIA"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: contains %s", file, bad)
			}
		}
	}
}

var functionBases = []string{"family-hub-user", "family-hub-user-authorizer", "family-hub-user-personality", "family-hub-user-family"}

// prod keeps short names; stg gets "-stg" so both stages share one AWS account.
func TestNamingPerStage(t *testing.T) {
	for _, stage := range stages {
		suffix := ""
		if stage != "prod" {
			suffix = "-" + stage
		}
		d := loadStage(t, "template.yaml", stage)
		api := props(resources(d, "AWS::Serverless::HttpApi")["IngressApi"])
		if api["Name"] != "family-hub-ingress-apigw"+suffix || str(api["StageName"]) != "Ref:Stage" {
			t.Errorf("%s: api name %v", stage, api["Name"])
		}
		want := map[string]bool{}
		for _, b := range functionBases {
			want[b+suffix] = true
		}
		groups := map[string]string{}
		for name, g := range resources(d, "AWS::Logs::LogGroup") {
			groups[name] = props(g)["LogGroupName"].(string)
		}
		for name, fn := range resources(d, "AWS::Serverless::Function") {
			fnName, _ := props(fn)["FunctionName"].(string)
			if !want[fnName] {
				t.Errorf("%s/%s: unexpected function name %q", stage, name, fnName)
			}
			lg := str(props(fn)["LoggingConfig"].(doc)["LogGroup"])
			if groups[strings.TrimPrefix(lg, "Ref:")] != "/aws/lambda/"+fnName {
				t.Errorf("%s/%s: log group %q does not match function", stage, name, groups[strings.TrimPrefix(lg, "Ref:")])
			}
		}
	}
}

// A stg deploy (same AWS account) must never be able to modify prod functions or
// log groups, and prod lists its functions exactly.
func TestStgDeployCannotTouchProd(t *testing.T) {
	res := loadYAML(t, "pipeline.yaml")["Resources"].(doc)
	for _, stage := range []string{"Stg", "Prod"} {
		var sts []doc
		for _, name := range []string{stage + "CloudFormationRole", stage + "AppPermissionsBoundary"} {
			r, ok := res[name]
			if !ok {
				t.Fatalf("missing %s", name)
			}
			sts = append(sts, statements(doc{"Resources": doc{name: r}})...)
		}
		for _, s := range sts {
			for _, r := range list(s["Resource"]) {
				arn := str(r)
				if !strings.Contains(arn, ":function:") && !strings.Contains(arn, ":log-group:/aws/lambda/") &&
					!strings.Contains(arn, ":table/") && !strings.Contains(arn, ":role/") {
					continue
				}
				if isSharedTable(arn) {
					continue // shared by design until launch
				}
				switch stage {
				case "Stg":
					if !strings.Contains(arn, "-stg") {
						t.Errorf("stg reaches non-stg resource %q", arn)
					}
				case "Prod":
					if strings.Contains(arn, "-stg") || strings.Contains(arn, "family-hub-*:") || strings.HasSuffix(arn, "family-hub-*") {
						t.Errorf("prod wildcard could include stg: %q", arn)
					}
					if strings.Contains(arn, ":function:") && strings.Contains(arn, "*") {
						t.Errorf("prod must list functions exactly, got %q", arn)
					}
				}
			}
		}
	}
}

func isSharedTable(arn string) bool {
	for _, name := range sharedTables {
		if strings.HasSuffix(arn, ":table/"+name) || strings.HasSuffix(arn, ":table/"+name+"/index/gsi1") {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// One button: stg deploys automatically, prod waits for a single manual approval
// and reuses the package built (and tested) for stg.
func TestPipelinePromotesSamePackageWithOneApproval(t *testing.T) {
	p := props(resources(loadYAML(t, "pipeline.yaml"), "AWS::CodePipeline::Pipeline")["Pipeline"])
	var order []string
	approvals := 0
	for _, st := range p["Stages"].([]any) {
		stage := st.(doc)
		order = append(order, stage["Name"].(string))
		for _, a := range stage["Actions"].([]any) {
			act := a.(doc)
			typ := act["ActionTypeId"].(doc)
			switch typ["Category"] {
			case "Approval":
				approvals++
				if stage["Name"] != "PromoteToProd" {
					t.Errorf("approval only allowed before prod, found in %v", stage["Name"])
				}
			case "Build":
				if stage["Name"] != "Build" {
					t.Errorf("package must be built once, found build in %v", stage["Name"])
				}
			case "Deploy":
				cfg := act["Configuration"].(doc)
				if cfg["ActionMode"] == "CHANGE_SET_REPLACE" {
					if in := act["InputArtifacts"].([]any)[0].(doc)["Name"]; in != "Packaged" {
						t.Errorf("%s deploys %v instead of the tested package", act["Name"], in)
					}
				}
			}
		}
	}
	if strings.Join(order, ",") != "Source,Build,DeployData,DeployStg,PromoteToProd" || approvals != 1 {
		t.Fatalf("stages %v, approvals %d", order, approvals)
	}
}

// templateRoutes maps function logical id -> route keys, and lists public routes.
func templateRoutes(t *testing.T) (map[string][]string, []string) {
	out := map[string][]string{}
	var public []string
	for name, fn := range resources(loadYAML(t, "template.yaml"), "AWS::Serverless::Function") {
		events, _ := props(fn)["Events"].(doc)
		out[name] = []string{}
		for _, e := range events {
			ev := e.(doc)
			if ev["Type"] != "HttpApi" {
				continue
			}
			p := ev["Properties"].(doc)
			key := p["Method"].(string) + " " + p["Path"].(string)
			out[name] = append(out[name], key)
			if auth, ok := p["Auth"].(doc); ok && auth["Authorizer"] == "NONE" {
				public = append(public, key)
			}
		}
		sort.Strings(out[name])
	}
	sort.Strings(public)
	return out, public
}

var ginParam = regexp.MustCompile(`:([A-Za-z]+)`)

// ginKeys lists the Gin routes as "METHOD /path/{param}" (gateway/OpenAPI syntax).
func ginKeys(register func(*gin.Engine)) []string {
	r := web.New(logx.New(&bytes.Buffer{}, slog.LevelError))
	register(r)
	var keys []string
	for _, rt := range r.Routes() {
		keys = append(keys, rt.Method+" "+ginParam.ReplaceAllString(rt.Path, "{$1}"))
	}
	sort.Strings(keys)
	return keys
}

// Routes are identical in the Gin engines, the gateway and the OpenAPI contract.
func TestRoutesMatchCodeTemplateAndOpenAPI(t *testing.T) {
	opts := idempotency.Options{Store: store.NewMemory(), Clock: clock.System{}, TTL: func(context.Context) time.Duration { return time.Hour }, Log: logx.New(&bytes.Buffer{}, slog.LevelError)}
	code := map[string][]string{
		"UserFunction":            ginKeys((&user.Service{}).Register),
		"UserPersonalityFunction": ginKeys(personality.NewService(opts, nil).Register),
		"UserFamilyFunction":      ginKeys(family.NewService(opts, nil, nil).Register),
		"UserAuthorizerFunction":  {},
	}
	tmpl, public := templateRoutes(t)
	var all []string
	for fn, keys := range tmpl {
		if strings.Join(keys, ",") != strings.Join(code[fn], ",") {
			t.Errorf("%s: template %v != code %v", fn, keys, code[fn])
		}
		all = append(all, keys...)
	}
	sort.Strings(all)

	spec, err := openapi3.NewLoader().LoadFromFile("api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var specKeys, specPublic []string
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			specKeys = append(specKeys, method+" "+path)
			if op.Security != nil && len(*op.Security) == 0 {
				specPublic = append(specPublic, method+" "+path)
			}
		}
	}
	sort.Strings(specKeys)
	sort.Strings(specPublic)
	if strings.Join(all, ",") != strings.Join(specKeys, ",") {
		t.Errorf("gateway routes %v\nOpenAPI routes  %v", all, specKeys)
	}
	if strings.Join(public, ",") != strings.Join(specPublic, ",") {
		t.Errorf("public routes: gateway %v, OpenAPI %v", public, specPublic)
	}
}
