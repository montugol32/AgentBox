# Migrating from AgentBox to Rekiln

[Project overview](../README.md)

Rekiln is the new name for AgentBox: **Recoverable workspaces for AI agents.**
The HTTP endpoint paths and checkpoint reference schema are unchanged. Existing
Git commits and release tags retain their original contents; the rename is
recorded in the changelog's Unreleased section.

## Checkout and repository

The repository URL is `https://github.com/montugol32/rekiln.git`. Once the owner
has renamed the GitHub repository, update an existing checkout with:

```bash
git remote set-url origin https://github.com/montugol32/rekiln.git
```

For a checkout directory named `AgentBox`, run the following from its parent
directory, provided `Rekiln` does not already exist:

```bash
mv AgentBox Rekiln
ln -s Rekiln AgentBox
cd Rekiln
```

The compatibility symlink keeps old absolute paths usable. Saved checkpoint
references and agent sessions can contain paths into the original checkout.
Keep that symlink while those artifacts are in use. Do not mass-rewrite archive
bytes or generated session history: checkpoint hashes and conversation positions
must remain consistent.

## Commands and source names

| Previous name | Rekiln name |
| --- | --- |
| `cmd/agentbox-server` | `cmd/rekiln-server` |
| `example.com/agentbox` | `github.com/montugol32/rekiln` |
| `agentbox-c:dev` | `rekiln-c:dev` |
| `agentbox-client.ts`, `AgentBoxClient` | `rekiln-client.ts`, `RekilnClient` |
| `agentbox-tool.ts` | `rekiln-tool.ts` |
| `agentbox_exec` for new agent conversations | `rekiln_exec` |

Update direct source imports to the new module and filenames. Rebuild the
sandbox image before starting the renamed server:

```bash
make image
make server
```

Existing containers retain their original image. Rebuilding does not modify
them or remove the old image tag. Checkpoint restoration uses the current
runtime image, as it did before the rename.

## Configuration compatibility

| Preferred setting | Accepted legacy setting |
| --- | --- |
| `REKILN_MAX_EXECUTIONS` | `AGENTBOX_MAX_EXECUTIONS` |
| `REKILN_MAX_SANDBOXES` | `AGENTBOX_MAX_SANDBOXES` |
| `REKILN_WARM_POOL_SIZE` | `AGENTBOX_WARM_POOL_SIZE` |
| `REKILN_RUN_DIRECTORY` | `AGENTBOX_RUN_DIRECTORY` |

The Rekiln setting takes precedence when present. An explicitly empty Rekiln
setting is rejected rather than falling back to a legacy value. Defaults and
validation rules are otherwise unchanged. Gemini authentication settings retain
their provider names, including `GEMINI_API_KEY` and `GEMINI_MODEL`.

## Existing containers and clients

New containers carry both `rekiln.managed=true` and `agentbox.managed=true`.
Ownership checks, startup admission inventory, and stale-created recovery
recognize either label and deduplicate containers carrying both. Legacy
containers therefore continue to count toward capacity and can be removed
through the same API.

To inspect both generations, run these separately; a container carrying both
labels will appear in both outputs:

```bash
docker ps -a --filter label=rekiln.managed=true
docker ps -a --filter label=agentbox.managed=true
```

Allocation responses provide both `X-Rekiln-Allocation-Source` and the legacy
`X-AgentBox-Allocation-Source` header. Existing HTTP clients continue to use the
same methods, paths, request JSON, and execution-result JSON.

New agent conversations expose `rekiln_exec`. When resuming a saved branch
containing `agentbox_exec` tool calls or results, the runner retains that
historical tool name for the restored conversation. It still exposes only one
execution tool. Saved messages are not rewritten.
