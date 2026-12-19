import assert from 'node:assert/strict'
import { test } from 'vitest'
import { githubSourceURL, readableState, statusTitle } from '../src/review-api.ts'
import type { Status } from '../src/review-api.ts'

function withPassword(value: string) {
  const url = new URL(value)
  url.username = 'user'
  url.password = 'pw'
  return url.href
}

test('githubSourceURL accepts only HTTPS pull request pages on github.com', () => {
  const accepted = [
    'https://github.com/NerdsWhoFish/ReviewRabbit/pull/12',
    'https://github.com/NerdsWhoFish/ReviewRabbit/pull/12/',
    'https://github.com/NerdsWhoFish/ReviewRabbit/pull/12/files',
  ]
  for (const url of accepted) assert.equal(githubSourceURL(url), url)

  const rejected = [
    undefined,
    '',
    'javascript:alert(1)',
    'JavaScript://github.com/%0aalert(1)',
    'http://github.com/NerdsWhoFish/ReviewRabbit/pull/12',
    'https://github.com.evil.example/NerdsWhoFish/ReviewRabbit/pull/12',
    'https://evil.example/github.com/NerdsWhoFish/ReviewRabbit/pull/12',
    'https://user@github.com/NerdsWhoFish/ReviewRabbit/pull/12',
    withPassword('https://github.com/NerdsWhoFish/ReviewRabbit/pull/12'),
    'https://github.com:8443/NerdsWhoFish/ReviewRabbit/pull/12',
    'https://github.com/NerdsWhoFish/ReviewRabbit/issues/12',
    'https://github.com/NerdsWhoFish/ReviewRabbit/pull/12/commits',
    'https://github.com/NerdsWhoFish/ReviewRabbit/pull/abc',
    'not a url',
  ]
  for (const url of rejected) assert.equal(githubSourceURL(url), undefined, String(url))
})

test('githubSourceURL keeps the fragment of a review comment link', () => {
  const url = 'https://github.com/o/r/pull/3#discussion_r42'
  assert.equal(githubSourceURL(url), url)
})

test('statuses unknown to this build get a readable generic label', () => {
  assert.equal(statusTitle('handoff_unconfirmed' as Status), 'Handoff unconfirmed')
  assert.equal(statusTitle('awaitingConfirmation' as Status), 'Awaiting confirmation')
  assert.equal(statusTitle('pending'), 'Needs review')
  assert.equal(statusTitle('toString' as Status), 'To string')
  assert.equal(readableState(undefined), 'Unknown')
  assert.equal(readableState('in-progress'), 'In progress')
})
