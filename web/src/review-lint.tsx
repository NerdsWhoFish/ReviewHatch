import type { Finding } from './review-api'
import { findingKey } from './review-findings'
import './review-lint.css'

function findingLocation({ path, line, column }: Finding, inline: boolean) {
  const hasColumn = column !== undefined && column > 0
  if (inline) return hasColumn ? `Column ${column}` : undefined
  if (!path || !line || line < 1) return path
  return hasColumn ? `${path}:${line}:${column}` : `${path}:${line}`
}

export function LintFindings({ findings, inline = false }: { findings?: readonly Finding[]; inline?: boolean }) {
  if (!findings?.length) return null
  return (
    <ul className="lint-findings" data-inline={inline || undefined} aria-label="Lint findings">
      {findings.map(finding => {
        const { linter, rule, severity, message, blocking } = finding
        const level = severity || 'finding'
        const tone = blocking || level === 'error' || level === 'fatal' ? 'error' : level
        const label = level[0].toUpperCase() + level.slice(1)
        const location = findingLocation(finding, inline)
        return (
          <li key={findingKey(finding)} data-tone={tone}>
            <div className="lint-finding-meta">
              <strong>{blocking ? `Blocking ${level}` : label}</strong>
              {linter && <span>{linter}</span>}
              {rule && <code>{rule}</code>}
              {location && <span>{location}</span>}
            </div>
            <p>{message}</p>
          </li>
        )
      })}
    </ul>
  )
}
