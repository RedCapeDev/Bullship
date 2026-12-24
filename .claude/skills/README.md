# Outside skills

Instructions for Claude, copied from other projects at a fixed commit. They contain text only: no scripts and no hooks.

| Skill | Source | Commit | Licence | Changed here |
|---|---|---|---|---|
| `svelte-core-bestpractices` | [sveltejs/ai-tools](https://github.com/sveltejs/ai-tools) | `32e081d9b0e5f444bbdfda1cdad6a67a57275692` | MIT | No |
| `golang-concurrency` | [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) | `545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf` | MIT | Yes |
| `golang-safety` | [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) | `545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf` | MIT | Yes |

Changes in the two Go skills: a "Bullship rules" section at the top, no `allowed-tools` line, because it would approve shell commands and edits without a question, no `openclaw` metadata, and no `evals` folder.

To update a skill, read the full difference between the two commits first, as for a new dependency. Then update the commit in this table.
