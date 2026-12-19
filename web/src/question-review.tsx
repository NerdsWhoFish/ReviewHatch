import { useEffect, useRef, useState } from 'react'
import type { AgentQuestion, QuestionReply, Review } from './review-api'
import { errorMessage, post, reviewURL, statusTitle } from './review-api'
import './question-review.css'

type Answer = { mode: 'option'; value: string } | { mode: 'other'; value: string }

function QuestionField({ question, answer, onChange }: {
  question: AgentQuestion
  answer: Answer | undefined
  onChange: (answer: Answer) => void
}) {
  const options = question.options ?? []
  return (
    <fieldset className="question-field">
      <legend>{question.header || question.question}</legend>
      {question.header && question.header !== question.question && <p className="question-prompt">{question.question}</p>}
      {options.map(({ label, description }, index) => (
        <label key={index} className="question-option">
          <input type="radio" name={question.id} checked={answer?.mode === 'option' && answer.value === label}
            onChange={() => onChange({ mode: 'option', value: label })} />
          <span><strong>{label}</strong>{description && <small>{description}</small>}</span>
        </label>
      ))}
      {options.length > 0 && question.isOther && (
        <label className="question-option">
          <input type="radio" name={question.id} checked={answer?.mode === 'other'}
            onChange={() => onChange({ mode: 'other', value: '' })} />
          <span><strong>Write my own answer</strong></span>
        </label>
      )}
      {(options.length === 0 || answer?.mode === 'other') && (
        <label className="question-text">Your answer
          <textarea rows={3} value={answer?.mode === 'other' ? answer.value : ''}
            onChange={event => onChange({ mode: 'other', value: event.target.value })} required />
        </label>
      )}
    </fieldset>
  )
}

function QuestionReplies({ replies }: { replies: QuestionReply[] }) {
  return (
    <section className="question-replies" aria-labelledby="question-replies-title">
      <h3 id="question-replies-title">Answers submitted through ReviewRabbit</h3>
      <dl>
        {replies.map(reply => (
          <div key={reply.id}>
            <dt>
              <strong>{reply.header || reply.question}</strong>
              {reply.header && reply.header !== reply.question && <span>{reply.question}</span>}
            </dt>
            <dd>{reply.answer}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

export function QuestionReview({ review, sessionLabel, sessionAgent, backTo, onRefresh, onComplete }: {
  review: Review
  sessionLabel?: string
  sessionAgent?: string
  backTo: string
  onRefresh: () => void
  onComplete: (action: 'answer' | 'dismiss') => void
}) {
  const [answers, setAnswers] = useState(new Map<string, Answer>())
  const [busy, setBusy] = useState<'answer' | 'dismiss' | null>(null)
  const [error, setError] = useState('')
  const [submitted, setSubmitted] = useState(false)
  const heading = useRef<HTMLHeadingElement>(null)
  const questions = review.questions ?? []
  const replies = review.questionReplies ?? []
  const ready = questions.length > 0 && questions.every(question => Boolean(answers.get(question.id)?.value.trim()))
  const pending = review.status === 'pending'
  const awaitingAnswer = pending && (submitted || review.answerStatus === 'awaiting_confirmation')
  const useTerminal = sessionAgent === 'claude'

  useEffect(() => { heading.current?.focus({ preventScroll: true }) }, [])

  async function submit(event: React.SubmitEvent) {
    event.preventDefault()
    if (!ready || busy || !pending || awaitingAnswer) return
    setBusy('answer')
    setError('')
    try {
      const result = await post<Review>(reviewURL(review.id) + '/answer', {
        revision: review.revision,
        answers: Object.fromEntries(questions.map(question => [question.id, answers.get(question.id)?.value.trim()])),
      })
      if (result?.answerStatus === 'awaiting_confirmation') {
        setSubmitted(true)
        onRefresh()
        return
      }
      onRefresh()
      onComplete('answer')
    } catch (cause) {
      setError(errorMessage(cause))
      onRefresh()
    } finally {
      setBusy(null)
    }
  }

  async function dismiss() {
    if (busy || !pending || awaitingAnswer) return
    setBusy('dismiss')
    setError('')
    try {
      await post(reviewURL(review.id) + '/dismiss', { revision: review.revision })
      onRefresh()
      onComplete('dismiss')
    } catch (cause) {
      setError(errorMessage(cause))
      onRefresh()
    } finally {
      setBusy(null)
    }
  }

  return (
    <article className="review question-review" aria-label="Agent question">
      <header className="review-header">
        <div className="review-links"><a className="back-link" href={backTo}>← Inbox</a></div>
        <div className="review-meta">
          {sessionLabel && <span>{sessionLabel}</span>}
          <span className="status-badge" data-status={review.status}>{statusTitle(review.status)}</span>
        </div>
        <h2 ref={heading} tabIndex={-1}>{review.title || 'Agent question'}</h2>
      </header>
      {error && <p className="notice" role="alert">{error}</p>}
      {awaitingAnswer ? <p className="notice" role="status">Answers sent. Waiting for confirmation from the agent.</p> : pending ? (
        <form className="question-form" onSubmit={submit}>
          {questions.map(question => (
            <QuestionField key={question.id} question={question} answer={answers.get(question.id)}
              onChange={answer => setAnswers(previous => new Map(previous).set(question.id, answer))} />
          ))}
          <div className="review-actions">
            <button className="button" type="submit" disabled={!ready || busy !== null}>
              {busy === 'answer' ? 'Sending…' : 'Send answers'}
            </button>
            <button className="button button-outline" type="button" disabled={busy !== null} onClick={() => void dismiss()}>
              {busy === 'dismiss' ? 'Closing…' : useTerminal ? 'Answer in terminal' : 'Dismiss question'}
            </button>
          </div>
        </form>
      ) : replies.length > 0 ? <QuestionReplies replies={replies} /> : (
        <p className="review-reason">{review.reason || 'This question is no longer waiting for an answer.'}</p>
      )}
    </article>
  )
}
