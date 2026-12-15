import { refractor } from 'refractor/core'
import bash from 'refractor/bash'
import cpp from 'refractor/cpp'
import csharp from 'refractor/csharp'
import css from 'refractor/css'
import docker from 'refractor/docker'
import go from 'refractor/go'
import hcl from 'refractor/hcl'
import java from 'refractor/java'
import json from 'refractor/json'
import markdown from 'refractor/markdown'
import python from 'refractor/python'
import ruby from 'refractor/ruby'
import rust from 'refractor/rust'
import sql from 'refractor/sql'
import swift from 'refractor/swift'
import toml from 'refractor/toml'
import tsx from 'refractor/tsx'
import yaml from 'refractor/yaml'
import type { SyntaxLines, SyntaxRequest } from './syntax-language'

for (const grammar of [
  bash, cpp, csharp, css, docker, go, hcl, java, json, markdown, python, ruby,
  rust, sql, swift, toml, tsx, yaml,
]) refractor.register(grammar)

const tokenKinds = new Map(Object.entries({
  comment: 'comment', prolog: 'comment', doctype: 'comment',
  keyword: 'keyword', boolean: 'keyword', important: 'keyword', atrule: 'keyword',
  string: 'string', char: 'string', 'attr-value': 'string', regex: 'string',
  number: 'number', constant: 'number',
  function: 'function', 'function-variable': 'function',
  'class-name': 'type', builtin: 'type', namespace: 'type',
  property: 'property', 'attr-name': 'property', variable: 'property',
  operator: 'operator', punctuation: 'punctuation', tag: 'tag', selector: 'tag',
}))

type SyntaxNode = ReturnType<typeof refractor.highlight>['children'][number]

export class SyntaxTokenLimit extends Error {}

export function highlightSyntax({ language, source }: SyntaxRequest): SyntaxLines {
  if (!refractor.registered(language)) return []
  const rows: SyntaxLines = []
  let row = 0
  let column = 0
  let tokenCount = 0

  function visit(node: SyntaxNode, parentKind?: string) {
    if (node.type === 'element') {
      const classes = node.properties.className
      const kind = Array.isArray(classes)
        ? classes.map(className => tokenKinds.get(String(className))).find(Boolean) ?? parentKind
        : parentKind
      for (const child of node.children) visit(child, kind)
      return
    }
    if (node.type !== 'text') return

    for (const [index, text] of node.value.split('\n').entries()) {
      if (index > 0) {
        row++
        column = 0
      }
      const end = column + text.length
      if (parentKind && end > column) {
        if (++tokenCount > 50_000) throw new SyntaxTokenLimit('Syntax token limit exceeded')
        const tokens = rows[row] ??= []
        tokens.push({ start: column, end, kind: parentKind })
      }
      column = end
    }
  }

  for (const node of refractor.highlight(source, language).children) visit(node)
  return rows
}
