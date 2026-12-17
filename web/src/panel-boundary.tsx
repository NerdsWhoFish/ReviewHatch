import { Component } from 'react'
import type { ReactNode } from 'react'

interface Props {
  label: string
  // A new key, such as the next route, retries the panel.
  resetKey?: string
  children: ReactNode
}

interface State {
  failed: boolean
  resetKey?: string
}

// The root's onCaughtError already reports the error to telemetry.
export class PanelBoundary extends Component<Props, State> {
  state: State = { failed: false, resetKey: this.props.resetKey }

  static getDerivedStateFromError(): Partial<State> {
    return { failed: true }
  }

  static getDerivedStateFromProps(props: Props, state: State): Partial<State> | null {
    return props.resetKey === state.resetKey ? null : { failed: false, resetKey: props.resetKey }
  }

  render() {
    if (!this.state.failed) return this.props.children
    return (
      <div className="notice panel-error" role="alert">
        <p>{this.props.label} could not be displayed. Reload the page if trying again does not help.</p>
        <button type="button" className="text-button" onClick={() => this.setState({ failed: false })}>Try again</button>
      </div>
    )
  }
}
