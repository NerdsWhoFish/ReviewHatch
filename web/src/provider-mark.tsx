import codexMark from './provider-marks/codex.svg'

export function ProviderMark({ agent }: { agent?: string }) {
  if (agent === 'codex') return <img className="agent-mark provider-mark" src={codexMark} alt="Codex" title="Codex" />
  if (agent === 'claude') return <span className="agent-mark claude-mark" role="img" aria-label="Claude Code" title="Claude Code">C</span>
  const provider = agent || 'Unknown agent'
  return <span className="agent-mark session-icon" role="img" aria-label={provider} title={provider} />
}
