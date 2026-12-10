# Review {{.ReviewID}} approved with notes

Revision {{.Revision}}.
{{if .Message}}
{{.Message}}
{{end}}
{{range .Comments}}

- {{if .Path}}{{.Path}}{{if .Line}}:{{.Line}}{{if gt .EndLine .Line}}-{{.EndLine}}{{end}}{{end}}{{if .Side}} ({{.Side}}){{end}}: {{end}}{{.Text}}

{{end}}
