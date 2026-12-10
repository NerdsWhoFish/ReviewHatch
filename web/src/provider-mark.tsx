import codexMark from './provider-marks/codex.svg'

export function ProviderMark({ agent }: { agent?: string }) {
  if (agent === 'codex') return <img className="agent-mark provider-mark" src={codexMark} alt="Codex" title="Codex" />
  const provider = agent === 'claude' ? 'Claude Code' : agent || 'Unknown agent'
  return <span className="agent-mark session-icon" role="img" aria-label={provider} title={provider} />
}
