// SPDX-License-Identifier: Apache-2.0
import type { Schemas } from '../api'
import { CopyButton, SecretOnce } from './ui'

/** Shell-quote a value for a POSIX sh command line. */
export function shQuote(s: string): string {
  return /^[A-Za-z0-9_@%+=:,./-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`
}

/**
 * Token shown once, with the copy-paste command. The server's `command` never
 * contains the token, so the token goes in NICEDAY_TOKEN on its own line.
 */
export function EnrollResult({ node, onDone }: { node: Schemas['NodeWithToken']; onDone: () => void }) {
  const command = node.command || `niceday node --server ${shQuote(node.server_url)} --name ${shQuote(node.name)} ~/code`
  const full = `export NICEDAY_TOKEN=${shQuote(node.token)}\n${command}`
  return (
    <SecretOnce label={`Node token for ${node.name}`} value={node.token} onDone={onDone}>
      <p className="ticket-h">Paste this on {node.name}</p>
      <pre className="code" tabIndex={0} aria-label="Enrollment commands">
        <code>{full}</code>
      </pre>
      <div className="row-actions">
        <CopyButton text={full} label="Copy commands" />
      </div>
      <p className="small">
        It starts in observe: the node reports what it would tow and touches nothing. To let it tow when policy says so, add <code>--allow-tow</code>.
        Put the token in your secret store or the machine&apos;s environment, not in shell history you share.
      </p>
    </SecretOnce>
  )
}
