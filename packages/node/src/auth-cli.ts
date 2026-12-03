import { createInterface } from "node:readline/promises";
import { join } from "node:path";
import { ModelRuntime } from "@earendil-works/pi-coding-agent";
import { defaultAgentDir } from "./config.js";

/**
 * One-shot credential management for the local agent dir. Keys travel on
 * stdin, never argv or the environment, and the write goes through Pi's
 * `AuthStorage` (process-file lock, 0600), so no PiNest code touches the file
 * itself. A running node picks the change up on its next model listing, which
 * refreshes from disk; no restart is needed.
 */
export async function runAuthCommand(args: readonly string[]): Promise<number> {
  const [sub, provider] = args;
  const usage = () => {
    process.stderr.write(
      [
        "Usage:",
        "  pi-nest-node auth list                 — providers with stored credentials",
        "  pi-nest-node auth set <provider>       — read an API key from stdin",
        "  pi-nest-node auth remove <provider>    — delete the stored credential",
        "",
        "The agent dir defaults to ~/.pi-nest/agent (PI_NEST_NODE_AGENT_DIR).",
        "",
      ].join("\n"),
    );
  };
  if (sub === "list") {
    if (provider !== undefined) {
      usage();
      return 2;
    }
    return authList();
  }
  if (sub === "set") {
    if (provider === undefined || args.length > 2) {
      usage();
      return 2;
    }
    return authSet(provider);
  }
  if (sub === "remove") {
    if (provider === undefined || args.length > 2) {
      usage();
      return 2;
    }
    return authRemove(provider);
  }
  usage();
  return sub === undefined && provider === undefined ? 0 : 2;
}

function authPath(): string {
  return joinAgentDir("auth.json");
}

function joinAgentDir(...parts: string[]): string {
  return join(
    process.env["PI_NEST_NODE_AGENT_DIR"] ?? defaultAgentDir(),
    ...parts,
  );
}

async function authList(): Promise<number> {
  const runtime = await ModelRuntime.create({ authPath: authPath() });
  const credentials = await runtime.listCredentials();
  if (credentials.length === 0) {
    process.stdout.write("no stored credentials\n");
    return 0;
  }
  for (const credential of credentials) {
    const status = runtime.getProviderAuthStatus(credential.providerId);
    const source = status.source ?? "unknown";
    const state = status.configured ? "configured" : "unresolved";
    process.stdout.write(`${credential.providerId}\t${credential.type}\t${state}\t${source}\n`);
  }
  return 0;
}

async function authSet(provider: string): Promise<number> {
  const key = await readStdinLine(`API key for ${provider}: `);
  if (key === null || key.trim().length === 0) {
    process.stderr.write("auth: no key on stdin\n");
    return 1;
  }
  const runtime = await ModelRuntime.create({ authPath: authPath() });
  await runtime.login(provider, "api_key", {
    prompt: async (prompt) => {
      if (prompt.type !== "secret") {
        throw new Error(
          `provider ${provider} requires an interactive login; use pi's own auth flow`,
        );
      }
      return key.trim();
    },
    notify: () => undefined,
  });
  await runtime.settleCredentialWrites();
  process.stdout.write(`stored credential for ${provider}\n`);
  return 0;
}

async function authRemove(provider: string): Promise<number> {
  const runtime = await ModelRuntime.create({ authPath: authPath() });
  await runtime.logout(provider);
  await runtime.settleCredentialWrites();
  process.stdout.write(`removed credential for ${provider}\n`);
  return 0;
}

/** One line from stdin, prompt on stderr so the key never appears in a log. */
async function readStdinLine(prompt: string): Promise<string | null> {
  if (process.stdin.isTTY !== true) {
    const chunks: Buffer[] = [];
    for await (const chunk of process.stdin) {
      chunks.push(chunk as Buffer);
      const text = Buffer.concat(chunks).toString("utf8");
      const newline = text.indexOf("\n");
      if (newline >= 0) {
        return text.slice(0, newline);
      }
    }
    const rest = Buffer.concat(chunks).toString("utf8");
    return rest.length > 0 ? rest : null;
  }
  const rl = createInterface({ input: process.stdin, output: process.stderr });
  try {
    return await rl.question(prompt);
  } finally {
    rl.close();
  }
}
