package http

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
)

var exportedSurface = []string{
	"const AccessOptional",
	"const AccessPublic",
	"const AccessRequired",
	"const ModuleName",
	"const OrderInnermost",
	"const OrderOutermost",
	"const PathRemainderExtensionKey",
	"const ScopeSystem",
	"const ScopeTenants",
	"const StageAuthorize",
	"const StageGuard",
	"const TypeStepUp",
	"const StageIdentify",
	"const StageObserve",
	"const StageRecord",
	"const StageThrottle",
	"const ToolExtensionKey",
	"embed Failure.error",
	"field Body.MediaType",
	"field Body.Structure",
	"field ErrorShape.MediaType",
	"field ErrorShape.Structure",
	"field Entry.Derived",
	"field Entry.Endpoint",
	"field Fault.Detail",
	"field Fault.Extensions",
	"field Fault.Headers",
	"field Fault.Status",
	"field Fault.Title",
	"field Fault.Type",
	"field Header.Description",
	"field Header.Name",
	"field Header.Value",
	"field HeaderValue.Name",
	"field HeaderValue.Value",
	"field Meta.ClientIP",
	"field Meta.ContentLength",
	"field Meta.Route",
	"field Middleware.After",
	"field Middleware.Before",
	"field Middleware.Handler",
	"field Middleware.Name",
	"field Middleware.Order",
	"field Middleware.Provides",
	"field Middleware.Stage",
	"field Operation.Description",
	"field Operation.ID",
	"field Operation.Method",
	"field Operation.Path",
	"field Operation.Request",
	"field Operation.Responses",
	"field Operation.Summary",
	"field Operation.Tool",
	"field OperationDescriptor.Description",
	"field OperationDescriptor.ID",
	"field OperationDescriptor.Input",
	"field OperationDescriptor.Method",
	"field OperationDescriptor.Path",
	"field OperationDescriptor.Request",
	"field OperationDescriptor.Responses",
	"field OperationDescriptor.Simple",
	"field OperationDescriptor.SuccessBody",
	"field OperationDescriptor.SuccessStatus",
	"field OperationDescriptor.Summary",
	"field OperationDescriptor.Tool",
	"field Outcome.Failed",
	"field Outcome.Panicked",
	"field Outcome.Problem",
	"field Problem.Cause",
	"field Problem.Detail",
	"field Problem.Extensions",
	"field Problem.Instance",
	"field Problem.Status",
	"field Problem.Title",
	"field Problem.Type",
	"field ProblemDocument.Detail",
	"field ProblemDocument.Extensions",
	"field ProblemDocument.Instance",
	"field ProblemDocument.Status",
	"field ProblemDocument.Title",
	"field ProblemDocument.Type",
	"field RequestBody.Description",
	"field RequestBody.MediaType",
	"field RequestBody.Name",
	"field RequestBody.Required",
	"field Response.Body",
	"field Response.Description",
	"field Response.Headers",
	"field Response.ProblemType",
	"field Response.Status",
	"field ReturnedFailure.Operation",
	"field ReturnedFailure.Status",
	"field ReturnedFailure.Declared",
	"field ReturnedFailure.Err",
	"field ReplyOperation.Description",
	"field ReplyOperation.ID",
	"field ReplyOperation.Method",
	"field ReplyOperation.Path",
	"field ReplyOperation.Request",
	"field ReplyOperation.Responses",
	"field ReplyOperation.Summary",
	"field ReplyOperation.Tool",
	"field Operation.Access",
	"field OperationDescriptor.Access",
	"field ReplyOperation.Access",
	"field Spec.Document",
	"field Spec.Endpoint",
	"field Spec.Prefix",
	"field Spec.Scope",
	"field Spec.Version",
	"field Tool.Description",
	"field Tool.Destructive",
	"field Tool.Idempotent",
	"field Tool.OpenWorld",
	"field Tool.ReadOnly",
	"field Tool.Servers",
	"field ToolExtension.Description",
	"field ToolExtension.Destructive",
	"field ToolExtension.Idempotent",
	"field ToolExtension.OpenWorld",
	"field ToolExtension.ReadOnly",
	"field ToolExtension.Servers",
	"func ExportTool",
	"func Optional",
	"func Public",
	"func BindJSON",
	"func BytesReply",
	"func DefaultErrorShape",
	"func DefaultFailureGrade",
	"func DrainContext",
	"func Draining",
	"func EmptyReply",
	"func EntryOf",
	"func ErrorResponse",
	"func Fail",
	"func Failures",
	"func IsStepUp",
	"func JSONReply",
	"func MarkStepUp",
	"func Module",
	"func NewOperation",
	"func NewReplyOperation",
	"func NewSSEWriter",
	"func OperationOf",
	"func OutcomeOf",
	"func ProblemResponse",
	"func ProblemResponseOf",
	"func RedirectReply",
	"func RouteOperation",
	"func SSEReply",
	"func StreamReply",
	"func WithCookies",
	"func WithHeaders",
	"method Declared.Descriptor",
	"method Dispatcher.Dispatch",
	"method Endpoint.Accepting",
	"method Endpoint.Route",
	"method Endpoint.Use",
	"method ErrorResponder.RespondError",
	"method Failure.StatusCode",
	"method FailureGrader.GradeFailure",
	"method ListenerAddresses.ListenAddr",
	"method Fault.Error",
	"method Fault.Problem",
	"method Fault.StatusCode",
	"method ProblemDocument.MarshalJSON",
	"method ProblemDocument.UnmarshalJSON",
	"method ReplyOperation.Descriptor",
	"method ReplyOperation.Handle",
	"method RouteGuard.Guard",
	"method TenantAdminRouteGuard.GuardTenantAdmin",
	"method Router.Endpoint",
	"method Router.Endpoints",
	"method SSEWriter.Send",
	"method SSEWriter.SetWriteDeadline",
	"method Access.Valid",
	"method Scope.Valid",
	"method Tool.Extension",
	"method Spec.APIRoot",
	"method Spec.ResolvePath",
	"type Access",
	"type Body",
	"type Declared",
	"type Dispatcher",
	"type Endpoint",
	"type Entry",
	"type ErrorResponder",
	"type ErrorShape",
	"type Failure",
	"type FailureGrader",
	"type Fault",
	"type Header",
	"type HeaderValue",
	"type ListenerAddresses",
	"type Meta",
	"type Middleware",
	"type Operation",
	"type OperationDescriptor",
	"type OperationOption",
	"type Operations",
	"type Outcome",
	"type Problem",
	"type ProblemDocument",
	"type Reply",
	"type ReplyOperation",
	"type RequestBody",
	"type ReturnedFailure",
	"type Response",
	"type RouteGuard",
	"type Scope",
	"type Router",
	"type SSEWriter",
	"type Spec",
	"type Stage",
	"type TenantAdminRouteGuard",
	"type Tool",
	"type ToolExtension",
	"var ErrClaimConflict",
	"var ErrDrainTimeout",
	"var ErrDraining",
	"var ErrInvalidConfig",
	"var ErrInvalidSpec",
	"var ErrListen",
	"var ErrMiddlewareCycle",
	"var ErrNotAccepting",
	"var ErrRouteConflict",
	"var ErrStageConflict",
	"var ErrUnclaimedRoute",
	"var ErrUnknownEndpoint",
	"var ErrUnknownListener",
}

var (
	_ func(Endpoint, string, string, ...gin.HandlerFunc) = Endpoint.Route
	_ func(*gin.Context, Problem)                        = Fail
	_ gin.HandlerFunc                                    = Middleware{}.Handler
)

// TestExportedSurfaceIsPinned compares the declarations the source really exports with the list
// above, in both directions: a symbol added to the code and not to the list fails.
func TestExportedSurfaceIsPinned(t *testing.T) {
	_, files := parseProductionFiles(t)
	got := collectExported(files)
	want := slices.Clone(exportedSurface)
	slices.Sort(want)
	slices.Sort(got)

	for _, entry := range got {
		if !slices.Contains(want, entry) {
			t.Errorf("the source exports %q, which the pinned surface does not list. "+
				"Add it to exportedSurface only after deciding it belongs on the surface", entry)
		}
	}
	for _, entry := range want {
		if !slices.Contains(got, entry) {
			t.Errorf("the pinned surface lists %q, which the source no longer exports. "+
				"Removing an entry is a breaking change for every dependant", entry)
		}
	}
}

func collectExported(files []*ast.File) []string {
	var out []string
	for _, file := range files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil {
					out = append(out, "func "+d.Name.Name)
					continue
				}
				if recv := receiverName(d.Recv); recv != "" {
					out = append(out, "method "+recv+"."+d.Name.Name)
				}
			case *ast.GenDecl:
				out = append(out, exportedFromGenDecl(d)...)
			}
		}
	}
	return out
}

func receiverName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if index, ok := expr.(*ast.IndexExpr); ok {
		expr = index.X
	}
	ident, ok := expr.(*ast.Ident)
	if !ok || !ident.IsExported() {
		return ""
	}
	return ident.Name
}

func exportedFromGenDecl(d *ast.GenDecl) []string {
	var out []string
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.ValueSpec:
			kind := "var"
			if d.Tok == token.CONST {
				kind = "const"
			}
			for _, name := range s.Names {
				if name.IsExported() {
					out = append(out, kind+" "+name.Name)
				}
			}
		case *ast.TypeSpec:
			if !s.Name.IsExported() {
				continue
			}
			out = append(out, "type "+s.Name.Name)
			out = append(out, exportedMembers(s)...)
		}
	}
	return out
}

func exportedMembers(s *ast.TypeSpec) []string {
	var out []string
	switch underlying := s.Type.(type) {
	case *ast.StructType:
		for _, field := range underlying.Fields.List {
			for _, name := range field.Names {
				if name.IsExported() {
					out = append(out, "field "+s.Name.Name+"."+name.Name)
				}
			}
		}
	case *ast.InterfaceType:
		for _, method := range underlying.Methods.List {
			if len(method.Names) == 0 {
				out = append(out, "embed "+s.Name.Name+"."+types.ExprString(method.Type))
				continue
			}
			for _, name := range method.Names {
				if name.IsExported() {
					out = append(out, "method "+s.Name.Name+"."+name.Name)
				}
			}
		}
	}
	return out
}
