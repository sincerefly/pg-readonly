package policy

import (
	pg "github.com/pganalyze/pg_query_go/v6"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"google.golang.org/protobuf/reflect/protoreflect"
	"strings"
	"unicode/utf8"
)

const MaxInput = 64 * 1024
const maxNodes = 20000
const maxDepth = 128

func deny(code string) *failure.Error {
	return failure.New(3, code, "Use a supported read-only SELECT expression.")
}
func Validate(sql string) error {
	if len(sql) > MaxInput {
		e := failure.New(4, "INPUT_TOO_LARGE", "SQL input exceeds limit.")
		e.Limit = MaxInput
		return e
	}
	if strings.TrimSpace(sql) == "" || !utf8.ValidString(sql) || strings.ContainsRune(sql, 0) {
		return failure.New(2, "INVALID_SQL", "Expected one UTF-8 SQL statement.")
	}
	tree, err := pg.Parse(sql)
	if err != nil || len(tree.GetStmts()) == 0 {
		return failure.New(2, "INVALID_SQL", "SQL could not be parsed.")
	}
	if len(tree.Stmts) != 1 {
		return deny("MULTIPLE_STATEMENTS")
	}
	n := tree.Stmts[0].Stmt
	if n.GetSelectStmt() == nil {
		return deny("POLICY_DENIED")
	}
	w := walker{}
	return w.walk(n.ProtoReflect(), nil, 0)
}

type scope map[string]bool
type walker struct{ nodes int }

func names(ns []*pg.Node) (string, bool) {
	if len(ns) == 2 && ns[0].GetString_().GetSval() == "pg_catalog" {
		ns = ns[1:]
	}
	if len(ns) != 1 || ns[0].GetString_() == nil {
		return "", false
	}
	return ns[0].GetString_().GetSval(), true
}
func member(x string, list string) bool {
	for _, v := range strings.Fields(list) {
		if x == v {
			return true
		}
	}
	return false
}
func operator(ns []*pg.Node) bool {
	if len(ns) == 0 {
		return true
	}
	n, ok := names(ns)
	return ok && member(n, "+ - * / % ^ = <> != < > <= >= ~~ !~~ ~~* !~~* || -> ->> #> #>> @> <@ ? ?| ?&")
}
func (w *walker) walk(m protoreflect.Message, s scope, depth int) error {
	w.nodes++
	if depth > maxDepth || w.nodes > maxNodes {
		return failure.New(4, "AST_LIMIT_EXCEEDED", "SQL is too complex.")
	}
	if len(m.GetUnknown()) != 0 {
		return deny("UNSUPPORTED_SYNTAX")
	}
	skipWith := false
	switch x := m.Interface().(type) {
	case *pg.SelectStmt:
		if x.IntoClause != nil || len(x.LockingClause) > 0 {
			return deny("POLICY_DENIED")
		}
		if len(x.WindowClause) > 0 || len(x.ValuesLists) > 0 {
			return deny("UNSUPPORTED_SYNTAX")
		}
		if x.WithClause != nil {
			if len(x.WithClause.ProtoReflect().GetUnknown()) != 0 || x.WithClause.Recursive || len(x.WithClause.Ctes) > 64 {
				return deny("UNSUPPORTED_SYNTAX")
			}
			next := scope{}
			for k, v := range s {
				next[k] = v
			}
			for _, node := range x.WithClause.Ctes {
				c := node.GetCommonTableExpr()
				if c == nil || c.Ctequery.GetSelectStmt() == nil || c.SearchClause != nil || c.CycleClause != nil {
					return deny("POLICY_DENIED")
				}
				if err := w.walk(node.ProtoReflect(), next, depth+1); err != nil {
					return err
				}
				next[c.Ctename] = true
			}
			s = next
			skipWith = true
		}
	case *pg.RangeVar:
		if x.Catalogname != "" || (x.Schemaname == "" && !s[x.Relname]) {
			return deny("UNSUPPORTED_SYNTAX")
		}
	case *pg.FuncCall:
		n, ok := names(x.Funcname)
		if !ok || !member(n, "count sum avg min max lower upper length trim btrim ltrim rtrim abs round now date_trunc extract timezone") {
			return deny("UNSUPPORTED_FUNCTION")
		}
		if x.Over != nil || x.AggWithinGroup || x.FuncVariadic {
			return deny("UNSUPPORTED_SYNTAX")
		}
	case *pg.A_Expr:
		if x.Kind < pg.A_Expr_Kind_AEXPR_OP || x.Kind > pg.A_Expr_Kind_AEXPR_NOT_BETWEEN_SYM {
			return deny("UNSUPPORTED_SYNTAX")
		}
		if !operator(x.Name) && !member(x.Kind.String(), "AEXPR_BETWEEN AEXPR_NOT_BETWEEN AEXPR_BETWEEN_SYM AEXPR_NOT_BETWEEN_SYM") {
			return deny("UNSUPPORTED_SYNTAX")
		}
	case *pg.SubLink:
		if !operator(x.OperName) {
			return deny("UNSUPPORTED_SYNTAX")
		}
	case *pg.SortBy:
		if len(x.UseOp) > 0 {
			return deny("UNSUPPORTED_SYNTAX")
		}
	case *pg.TypeName:
		n, ok := names(x.Names)
		if !ok || x.Setof || x.PctType || x.TypeOid != 0 || !member(n, "bool int2 int4 int8 numeric float4 float8 text varchar bpchar date time timestamp timestamptz interval uuid json jsonb bytea") {
			return deny("UNSUPPORTED_SYNTAX")
		}
	case *pg.Node, *pg.CommonTableExpr, *pg.Alias, *pg.ResTarget, *pg.ColumnRef, *pg.A_Star, *pg.A_Const, *pg.String, *pg.Integer, *pg.Float, *pg.Boolean, *pg.BitString, *pg.List, *pg.BoolExpr, *pg.NullTest, *pg.BooleanTest, *pg.JoinExpr, *pg.RangeSubselect, *pg.TypeCast, *pg.CoalesceExpr, *pg.CaseExpr, *pg.CaseWhen, *pg.MinMaxExpr, *pg.SQLValueFunction:
	default:
		return deny("UNSUPPORTED_SYNTAX")
	}
	var err error
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if skipWith && f.Name() == "with_clause" {
			return true
		}
		if f.Kind() != protoreflect.MessageKind {
			return true
		}
		if f.IsList() {
			l := v.List()
			for i := 0; i < l.Len(); i++ {
				if err = w.walk(l.Get(i).Message(), s, depth+1); err != nil {
					return false
				}
			}
		} else {
			err = w.walk(v.Message(), s, depth+1)
		}
		return err == nil
	})
	return err
}
