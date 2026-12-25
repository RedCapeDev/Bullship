import { createInterface } from 'node:readline'
import { BullshipClient } from '../../js/dist/index.js'

let client
const commands = {
  new: ({ url, key, env, context, reconnectMs, idleMs, experiments }) => {
    client = new BullshipClient({ url, key, env, context, reconnectMs, idleMs, experiments, onError: (e) => console.error(e.message) })
  },
  ready: ({ timeoutMs }) => client.ready({ timeoutMs }),
  enabled: ({ flag }) => client.isEnabled(flag),
  value: ({ flag, fallback }) => client.getValue(flag, fallback),
  readMany: ({ flag, count }) => {
    for (let i = 0; i < count; i++) client.getValue(flag, null)
  },
  track: ({ metric, value, count }) => {
    for (let i = 0; i < count; i++) client.track(metric, value === null ? undefined : Number(value))
  },
  close: () => client.close(),
}

for await (const line of createInterface({ input: process.stdin })) {
  const command = JSON.parse(line)
  let answer
  try {
    answer = { value: await commands[command.op](command) }
  } catch (e) {
    answer = { error: String(e) }
  }
  console.log(JSON.stringify(answer))
}
