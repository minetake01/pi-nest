export class ValidationError extends Error {
  readonly path: string;

  constructor(path: string, message: string) {
    super(`${path}: ${message}`);
    this.name = "ValidationError";
    this.path = path;
  }
}

export class InvalidGitRemoteUrlError extends Error {
  readonly input: string;

  constructor(input: string, reason: string) {
    super(`Invalid git remote URL ${JSON.stringify(input)}: ${reason}`);
    this.name = "InvalidGitRemoteUrlError";
    this.input = input;
  }
}
