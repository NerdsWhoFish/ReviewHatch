package reviewtools

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var lintLocation = regexp.MustCompile(`^(.+?):([0-9]+)(?::([0-9]+))?:?[ \t]+(.+)$`)
var lintLevel = regexp.MustCompile(`^(?:\[(error|fatal|warning|info|style)\]|(error|fatal|warning|info|style)(?:\[([\w.-]+)\])?:?)[ \t]+(.+)$`)
var markdownRule = regexp.MustCompile(`^(MD[0-9]+)(?:/[\w/-]+)?[ \t]+(.+)$`)

func locationFindings(raw []byte) ([]Finding, error) {
	var findings []Finding
	for line := range strings.SplitSeq(string(raw), "\n") {
		match := lintLocation.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if match == nil {
			continue
		}
		row, err := strconv.Atoi(match[2])
		if err != nil || row <= 0 {
			return nil, errors.New("invalid lint finding line")
		}
		finding := Finding{Path: match[1], Line: row, Message: match[4]}
		if match[3] != "" {
			column, err := strconv.Atoi(match[3])
			if err != nil || column <= 0 {
				return nil, errors.New("invalid lint finding column")
			}
			finding.Column = column
		}
		locatedMessage(&finding)
		findings = append(findings, finding)
		if len(findings) > 2048 {
			return nil, errors.New("lint findings exceed the review limit")
		}
	}
	return findings, nil
}

func locatedMessage(finding *Finding) {
	level := lintLevel.FindStringSubmatch(finding.Message)
	if level == nil {
		return
	}
	finding.Severity, finding.Rule, finding.Message = level[2], level[3], level[4]
	if level[1] != "" {
		finding.Severity = level[1]
		if start := strings.LastIndex(finding.Message, " ("); start >= 0 && strings.HasSuffix(finding.Message, ")") {
			rule := finding.Message[start+2 : len(finding.Message)-1]
			if validLabel(rule) {
				finding.Rule, finding.Message = rule, finding.Message[:start]
			}
		}
	} else if rule := markdownRule.FindStringSubmatch(finding.Message); rule != nil {
		finding.Rule, finding.Message = rule[1], rule[2]
	}
}
