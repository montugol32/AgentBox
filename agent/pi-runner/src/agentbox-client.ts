export interface ExecResult {
  stdout: string;
  stderr: string;
  exit_code: number;
  stdout_truncated: boolean;
  stderr_truncated: boolean;
}

export class AgentBoxHttpError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = "AgentBoxHttpError";
  }
}

export class AgentBoxClient {
  constructor(
    private readonly baseUrl = "http://127.0.0.1:8080",
  ) {}

  private async request(
    method: string,
    path: string,
    expectedStatuses: number[],
    body?: unknown,
    signal?: AbortSignal,
    timeoutMs = 30_000,
  ): Promise<Response> {
    const timeoutSignal = AbortSignal.timeout(timeoutMs);
    const requestSignal = signal ? AbortSignal.any([signal, timeoutSignal]) : timeoutSignal;
    const response = await fetch(`${this.baseUrl}${path}`, {
      method,
      headers: body === undefined
        ? {}
        : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: requestSignal,
    });

    if (!expectedStatuses.includes(response.status)) {
      const message = await response.text();
      throw new AgentBoxHttpError(
        response.status,
        `${method} ${path}: HTTP ${response.status}: ${message.slice(0, 500)}`,
        );
    }

    return response;
  }

  async create(): Promise<string> {
    const response = await this.request("POST", "/sandboxes", [201]);
    const body: unknown = await response.json();

    if (
      typeof body !== "object" ||
      body === null ||
      !("id" in body) ||
      typeof body.id !== "string" ||
      !/^[a-f0-9]{64}$/.test(body.id)
    ) {
      throw new Error("Invalid sandbox creation response");
    }

    return body.id;
  }

  async execute(id: string, argv: string[] , signal?: AbortSignal): Promise<ExecResult> {
    const response = await this.request(
      "POST",
      `/sandboxes/${encodeURIComponent(id)}/exec`,
      [200],
      { argv },
       signal,
    );

    const body: unknown = await response.json();

    if (
      typeof body !== "object" ||
      body === null ||
      !("stdout" in body) ||
      typeof body.stdout !== "string" ||
      !("stderr" in body) ||
      typeof body.stderr !== "string" ||
      !("exit_code" in body) ||
      !Number.isInteger(body.exit_code) ||
      !("stdout_truncated" in body) ||
      typeof body.stdout_truncated !== "boolean" ||
      !("stderr_truncated" in body) ||
      typeof body.stderr_truncated !== "boolean"
    ) {
      throw new Error("Invalid execution response");
    }

    return body as ExecResult;
  }

  async checkpoint(
    sandboxId: string,
    signal?: AbortSignal,
  ): Promise<string> {
    const response = await this.request(
      "POST",
      `/sandboxes/${encodeURIComponent(sandboxId)}/checkpoints`,
      [201],
      undefined,
      signal,
    );
    const body: unknown = await response.json();

    if (
      typeof body !== "object" ||
      body === null ||
      !("id" in body) ||
      typeof body.id !== "string" ||
      !/^[a-f0-9]{64}$/.test(body.id)
    ) {
      throw new Error("Invalid checkpoint creation response");
    }

    return body.id;
  }

  async restore(
    checkpointId: string,
    signal?: AbortSignal,
  ): Promise<string> {
    const response = await this.request(
      "POST",
      `/checkpoints/${encodeURIComponent(checkpointId)}/restore`,
      [201],
      undefined,
      signal,
      45_000,
    );
    const body: unknown = await response.json();

    if (
      typeof body !== "object" ||
      body === null ||
      !("id" in body) ||
      typeof body.id !== "string" ||
      !/^[a-f0-9]{64}$/.test(body.id) ||
      !("status" in body) ||
      body.status !== "running"
    ) {
      throw new Error("Invalid checkpoint restore response");
    }

    return body.id;
  }

  async remove(id: string): Promise<void> {
    const response = await this.request(
      "DELETE",
      `/sandboxes/${encodeURIComponent(id)}`,
      [204, 404],
    );

    // Consume any response body, including a 404 message.
    await response.text();
  }
}
