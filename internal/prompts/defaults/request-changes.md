# Changes requested for review {{.ReviewID}}

Revision {{.Revision}}.
The proposed edit was denied before writing.
Address the feedback and submit a new revision.
{{if .Message}}
{{.Message}}
{{end}}
{{range .Comments}}

- {{if .Path}}{{.Path}}{{if .Line}}:{{.Line}}{{if gt .EndLine .Line}}-{{.EndLine}}{{end}}{{end}}{{if .Side}} ({{.Side}}){{end}}: {{end}}{{.Text}}

{{end}}
