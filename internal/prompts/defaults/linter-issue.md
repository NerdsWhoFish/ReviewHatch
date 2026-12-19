# Required checks rejected review {{.ReviewID}}

Revision {{.Revision}} was denied before writing.
Address the findings and submit a new revision.
{{if .Message}}
{{.Message}}
{{end}}
{{range .Findings}}

- {{.Linter}}{{if .File}} · {{.File}}{{if .Line}}:{{.Line}}{{if .Column}}:{{.Column}}{{end}}{{end}}{{end}}{{if .Severity}} · {{.Severity}}{{end}}{{if .Rule}} ({{.Rule}}){{end}}: {{.Message}}

{{end}}
