package policy

import (
	"errors"
	pg "github.com/pganalyze/pg_query_go/v6"
	"github.com/pganalyze/pg_query_go/v6/parser"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"google.golang.org/protobuf/reflect/protoreflect"
	"strings"
	"unicode/utf8"
)

const MaxInput = 64 * 1024
const maxNodes = 20000
const maxDepth = 128
const Functions = "count sum avg min max lower upper length trim btrim ltrim rtrim abs round now date_trunc extract timezone to_char date_part substring replace concat floor ceil ceiling string_agg jsonb_array_length row_number rank dense_rank lag lead first_value last_value nth_value ntile percent_rank cume_dist like_escape"
const operators = "+ - * / % ^ = <> != < > <= >= ~~ !~~ ~~* !~~* ~ !~ ~* !~* || -> ->> #> #>> @> <@ ? ?| ?&"

// Union of PG17/18 pg_catalog functions callable with one composite-compatible
// argument. PostgreSQL may resolve a missing qualified column as f(row).
// Keep the list checked against the actual catalogs in integration tests.
const compositeFunctions = "any_out any_value anycompatible_out anycompatiblenonarray_out anyelement_out anynonarray_out array_agg concat count cume_dist dense_rank first_value hash_record json_agg json_agg_strict json_build_array json_build_object jsonb_agg jsonb_agg_strict jsonb_build_array jsonb_build_object lag last_value lead max min mode num_nonnulls num_nulls percent_rank pg_collation_for pg_column_compression pg_column_size pg_column_toast_chunk_id pg_restore_attribute_stats pg_restore_relation_stats pg_typeof quote_literal quote_nullable rank record_out record_send row_to_json to_json to_jsonb"
const sensitiveCatalogs = "pg_authid pg_shadow pg_auth_members pg_user_mapping pg_user_mappings pg_subscription pg_stat_activity pg_stat_replication pg_stat_wal_receiver pg_stat_subscription pg_stats pg_hba_file_rules pg_statistic pg_largeobject"

func FunctionNames() []string         { return strings.Fields(Functions) }
func OperatorNames() []string         { return strings.Fields(operators) }
func SensitiveCatalogNames() []string { return strings.Fields(sensitiveCatalogs) }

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
		f := failure.New(2, "INVALID_SQL", "SQL could not be parsed. Check the indicated position.")
		var pe *parser.Error
		if errors.As(err, &pe) && pe.Cursorpos > 0 {
			f.Position = pe.Cursorpos
		}
		return f
	}
	if len(tree.Stmts) != 1 {
		return deny("MULTIPLE_STATEMENTS")
	}
	n := tree.Stmts[0].Stmt
	if n.GetSelectStmt() == nil {
		return deny("POLICY_DENIED")
	}
	w := walker{sql: sql}
	return w.walk(n.ProtoReflect(), nil, 0)
}

type scope map[string]bool
type walker struct {
	nodes int
	sql   string
}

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
	return ok && member(n, operators)
}
func (w *walker) walk(m protoreflect.Message, s scope, depth int) (err error) {
	// AST locations are byte offsets; report 1-based character positions.
	defer func() {
		var f *failure.Error
		if errors.As(err, &f) && f.Node == "" {
			if _, wrapper := m.Interface().(*pg.Node); !wrapper {
				f.Node = string(m.Descriptor().Name())
				if l := m.Descriptor().Fields().ByName("location"); l != nil {
					pos := int(m.Get(l).Int())
					if pos >= 0 && pos < len(w.sql) {
						f.Position = utf8.RuneCountInString(w.sql[:pos]) + 1
					}
				}
			}
		}
	}()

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
		if x.Schemaname == "pg_catalog" && member(x.Relname, sensitiveCatalogs) {
			f := deny("SENSITIVE_CATALOG")
			f.Name = x.Relname
			f.Hint = "Direct access to this sensitive system relation is blocked."
			return f
		}
		if x.Catalogname != "" {
			return deny("UNSUPPORTED_SYNTAX")
		}
		if x.Schemaname == "" && !s[x.Relname] {
			f := deny("SCHEMA_REQUIRED")
			f.Name = x.Relname
			f.Hint = "Qualify the table with its schema (e.g. public.table_name)."
			return f
		}
	case *pg.FuncCall:
		n, ok := names(x.Funcname)
		if !ok || !member(n, Functions) {
			f := deny("UNSUPPORTED_FUNCTION")
			var parts []string
			for _, part := range x.Funcname {
				if v := part.GetString_(); v != nil {
					parts = append(parts, v.Sval)
				}
			}
			f.Name = strings.Join(parts, ".")
			return f
		}
		if x.AggWithinGroup || x.FuncVariadic {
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
	case *pg.ColumnRef:
		if len(x.Fields) > 1 {
			n := x.Fields[len(x.Fields)-1].GetString_().GetSval()
			if member(n, compositeFunctions) && !member(n, Functions) {
				f := deny("UNSUPPORTED_FUNCTION")
				f.Name = n
				f.Hint = "Qualified identifier may resolve to an unsupported whole-row function."
				return f
			}
		}
	case *pg.Node, *pg.CommonTableExpr, *pg.Alias, *pg.ResTarget, *pg.WindowDef, *pg.A_ArrayExpr, *pg.RowExpr, *pg.A_Star, *pg.A_Const, *pg.String, *pg.Integer, *pg.Float, *pg.Boolean, *pg.BitString, *pg.List, *pg.BoolExpr, *pg.NullTest, *pg.BooleanTest, *pg.JoinExpr, *pg.RangeSubselect, *pg.TypeCast, *pg.CoalesceExpr, *pg.CaseExpr, *pg.CaseWhen, *pg.MinMaxExpr, *pg.SQLValueFunction:
	default:
		return deny("UNSUPPORTED_SYNTAX")
	}
	childDepth := depth + 1
	if _, wrapper := m.Interface().(*pg.Node); wrapper {
		childDepth = depth
	}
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
				if err = w.walk(l.Get(i).Message(), s, childDepth); err != nil {
					return false
				}
			}
		} else {
			err = w.walk(v.Message(), s, childDepth)
		}
		return err == nil
	})
	return err
}

// IdentifierAt extracts a dotted identifier chain from the supplied SQL.
// Never include the database error message or the value of a literal.
func IdentifierAt(sql string, position int) string {
	if position < 1 {
		return ""
	}
	offset := 0
	for i := 1; i < position; i++ {
		if offset >= len(sql) {
			return ""
		}
		_, size := utf8.DecodeRuneInString(sql[offset:])
		offset += size
	}
	scan, e := pg.Scan(sql)
	if e != nil {
		return ""
	}
	var tokens []*pg.ScanToken
	for _, token := range scan.Tokens {
		if token.Token != pg.Token_SQL_COMMENT && token.Token != pg.Token_C_COMMENT {
			tokens = append(tokens, token)
		}
	}
	isIdentifier := func(i int) bool {
		if i < 0 || i >= len(tokens) {
			return false
		}
		t := tokens[i]
		return t.Token == pg.Token_IDENT || t.Token == pg.Token_UIDENT ||
			t.KeywordKind == pg.KeywordKind_UNRESERVED_KEYWORD || t.KeywordKind == pg.KeywordKind_COL_NAME_KEYWORD
	}
	isAttribute := func(i int) bool {
		// PostgreSQL allows keywords as attributes after a dot.
		return isIdentifier(i) || (i >= 0 && i < len(tokens) && tokens[i].KeywordKind != pg.KeywordKind_NO_KEYWORD)
	}
	isDot := func(i int) bool {
		return i >= 0 && i < len(tokens) && sql[tokens[i].Start:tokens[i].End] == "."
	}
	for i, t := range tokens {
		if int(t.Start) <= offset && offset < int(t.End) && (isIdentifier(i) || (isDot(i-1) && isAttribute(i))) {
			first, last := i, i
			for isDot(first - 1) {
				if !isIdentifier(first-2) && !(isDot(first-3) && isAttribute(first-2)) {
					return ""
				}
				first -= 2
			}
			for isDot(last + 1) {
				if !isAttribute(last + 2) {
					return ""
				}
				last += 2
			}
			var parts []string
			for j := first; j <= last; j += 2 {
				parts = append(parts, sql[tokens[j].Start:tokens[j].End])
			}
			name := strings.Join(parts, ".")
			if len(name) <= 128 {
				return name
			}
			return ""
		}
	}
	return ""
}
