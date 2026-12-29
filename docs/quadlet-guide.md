# Run agents on one server with Podman Quadlets

One server can run many agents, each with its own prompt, skills and MCP servers. `tarvik deploy --target quadlet`
turns your agent manifests into [Podman Quadlets](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html).
systemd then starts the agents at boot and restarts them after a crash.

The same manifests also work on OpenShift. See the [agent manifest guide](agent-manifest-guide.md).

```text
manifests/*.yaml  --tarvik deploy-->  quadlets/  --GitOps tool-->  server
   (you edit)       (laptop or CI)    (in Git)     (pulls)         systemd + Podman
```

This was tested with Podman 6.1 on Rocky Linux 10.3, with rootless containers and SELinux in enforcing mode.

## Write the manifests

Use one file per agent. You can sort the files into subfolders, for example one per department.

```yaml
apiVersion: tarvik.io/v1alpha1
kind: AgentManifest
metadata: {name: finance-anna, version: 1.0.0}
spec:
  base: {image: "ghcr.io/redhat-et/tarvik:0.23.1"}
  prompt: {text: You help the finance team.}
  skills:
    - {name: document-summarizer, image: "quay.io/skillimage/business/document-summarizer:1.2.0"}
  mcpServers:
    - {name: ledger, transport: streamable_http, url: "http://ledger-mcp:8000/mcp"}
  secrets:
    - {name: LLM_API_KEY, required: true, podmanSecret: finance-llm-key}
    - {name: LLM_BASE_URL, required: true, podmanSecret: llm-base-url}
    - {name: LLM_MODEL, required: true, podmanSecret: llm-model}
  deploy: {hostPort: 9001, resources: {limits: {cpu: 500m, memory: 128Mi}}}
```

- **Name:** only `a-z`, `0-9` and `-`. It becomes the name of the unit, the container and the host in the network.
- **Images:** use a version tag or a digest. Podman doesn't download an image again if one with the same name is
  present, so a new `latest` isn't used.
- **Model:** set `LLM_BASE_URL` and `LLM_MODEL` if you use your own model. Without them, Tarvik sends the key and the
  prompts to a public provider. The manifest has no field for plain variables, so declare them as secrets.
- **`podmanSecret`:** the name of the secret on the server. Agents can share one, for example per department. Without
  it, the name is the same as the variable.
- **`hostPort`:** publishes the agent on `127.0.0.1` of the server. Without it, only other containers in the network
  can reach the agent. For rootless containers, Podman starts two helper processes per published port, which took
  about 10 MiB per agent in our test. An agent that waits for work took 7–8 MiB.
- **MCP servers:** don't put keys into `url`, `args` or `env`, because these values are written to the output. A `stdio`
  server gets the agent's own environment, and so its secrets.

## Generate the Quadlets

```bash
tarvik deploy --target quadlet --manifest manifests/ --output quadlets/
```

The command checks all manifests first and writes nothing if one has an error. It then lists the secrets that must
exist on the server. Tarvik never writes the values of these secrets, and the same manifests always give the same
files, so commit `quadlets/` to Git. Reviewers then see exactly what will change on the server.

If you removed a manifest, delete the agent's unit and folder in `quadlets/` too, or generate into an empty folder. The
command lists old units but doesn't delete them.

## Prepare the server

Run these commands as the user that will own the agents:

```bash
loginctl enable-linger "$USER"     # keep the agents running without a login
printf '%s' "$LLM_API_KEY" | podman secret create finance-llm-key -
printf '%s' "$LLM_BASE_URL" | podman secret create llm-base-url -
printf '%s' "$LLM_MODEL" | podman secret create llm-model -
```

## Deploy without a GitOps tool

Copy the files and start the agents:

```bash
mkdir -p ~/.config/containers/systemd
cp -r quadlets/. ~/.config/containers/systemd/
systemctl --user daemon-reload
systemctl --user restart finance-anna
```

Repeat this after a change. To remove an agent, stop its service and delete its unit and folder. The container runs as
another user, so the config folders and files must be readable for everyone (`chmod -R a+rX`).

## Deploy from Git with orches

[orches](https://github.com/orches-team/orches) pulls a Git repository and starts, restarts and removes the agents. It
reads units only from the top folder, so the content of `quadlets/` must be the root of a repository or a branch.
orches keeps the config folders in its own copy of the repository, so generate the files with its path:

```bash
tarvik deploy --target quadlet --manifest manifests/ --output quadlets/ \
  --config-root %h/.config/orches/repo
```

Then follow the orches README for the rootless setup, with your repository.

| Change in Git | What happens on the server |
| --- | --- |
| New agent | It starts |
| New prompt, skill or MCP server | Only that agent restarts |
| Agent removed | It stops, and its workspace stays |

You can use other tools, for example Ansible with the
[Podman system role](https://github.com/linux-system-roles/podman). The label `io.tarvik.config-hash` in each unit
changes with the config files, so a tool that compares only unit files also sees a new prompt.

## Good to know

- **Network:** all agents share the network `tarvik` and can call each other by name. To separate
  groups of agents, use different servers.
- **Workspace:** each agent keeps its files in the volume `tarvik-<name>-workspace`. To delete it, run
  `podman volume rm tarvik-<name>-workspace`.
- **Ignored settings:** Podman has no equivalent for `resources.requests` and `serviceAccount`.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| The unit doesn't exist | `/usr/libexec/podman/quadlet -user -dryrun` shows errors in the files |
| The agent restarts every few minutes | `podman events --filter container=<name>`. systemd restarts an agent that fails three health checks |
| The state stays `activating` | `journalctl --user -u <name>`. Often an MCP server or a secret is missing. systemd tries again every 10 seconds |
| Answers start with a mock text | The agent has no `LLM_API_KEY` |
| A new skill version isn't used | Use a new image tag in the manifest |
