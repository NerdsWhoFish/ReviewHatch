import { createServer } from 'node:http'
import { readFile } from 'node:fs/promises'
import { resolve, extname, sep } from 'node:path'
import { inbox, navigation, records } from './data.mjs'

if (!process.argv[2]) {
  console.error('Usage: node website/_capture/serve.mjs <built application directory>')
  process.exit(1)
}

const root = resolve(process.argv[2])
try {
  await readFile(resolve(root, 'index.html'))
} catch {
  console.error('Could not read index.html in the built application directory.')
  process.exit(1)
}

const types = {
  '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml', '.png': 'image/png', '.ico': 'image/x-icon',
}

function scenarioFrom(referer) {
  if (!referer) return null
  try {
    return new URL(referer).searchParams.get('scenario')
  } catch {
    return null
  }
}

function respond(response, body, status = 200) {
  response.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(body))
}

createServer(async (request, response) => {
  const { pathname } = new URL(request.url, 'http://127.0.0.1')
  if (pathname === '/api/inbox') return respond(response, inbox(scenarioFrom(request.headers.referer)))
  if (pathname === '/api/events') {
    response.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' })
    response.write('retry: 750\nevent: heartbeat\ndata: {}\n\n')
    // Rapid navigations can exhaust Chrome's HTTP/1.1 connection pool.
    const expiry = setTimeout(() => response.end(), 6000)
    response.on('close', () => clearTimeout(expiry))
    return
  }
  if (pathname === '/api/telemetry') {
    response.writeHead(204).end()
    return
  }
  const route = pathname.match(/^\/api\/reviews\/([^/]+)(?:\/(navigate))?$/)
  if (route) {
    const found = records.find(record => record.id === route[1])
    if (!found) return respond(response, { error: 'Fixture review not found.' }, 404)
    if (route[2] === 'navigate') {
      try {
        const chunks = []
        for await (const chunk of request) chunks.push(chunk)
        return respond(response, navigation(JSON.parse(Buffer.concat(chunks).toString())))
      } catch {
        return respond(response, { error: 'Invalid fixture navigation request.' }, 400)
      }
    }
    return respond(response, found)
  }
  const path = resolve(root, '.' + (pathname === '/' ? '/index.html' : pathname))
  if (!path.startsWith(root + sep) || request.method !== 'GET') return respond(response, { error: 'Fixture route not found.' }, 404)
  try {
    const data = await readFile(path)
    response.writeHead(200, { 'Content-Type': types[extname(path)] ?? 'application/octet-stream' }).end(data)
  } catch {
    respond(response, { error: 'Fixture asset not found.' }, 404)
  }
}).listen(0, '127.0.0.1', function () { console.log(`http://127.0.0.1:${this.address().port}`) })
