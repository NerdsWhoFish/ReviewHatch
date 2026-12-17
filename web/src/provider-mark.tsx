import claudeMark from './provider-marks/claude.svg'
import codexMark from './provider-marks/codex.svg'

export function ProviderMark({ agent }: { agent?: string }) {
  if (agent === 'codex') return <img className="agent-mark provider-mark codex-mark" src={codexMark} alt="Codex" title="Codex" />
  if (agent === 'claude') return <img className="agent-mark provider-mark" src={claudeMark} alt="Claude Code" title="Claude Code" />
  const provider = agent || 'Unknown agent'
  return <span className="agent-mark session-icon" role="img" aria-label={provider} title={provider} />
}
