export interface Logger {
  info(message: string): void;
  error(message: string, error?: unknown): void;
}

export const consoleLogger: Logger = {
  info(message) {
    console.info(message);
  },
  error(message, error) {
    if (error === undefined) {
      console.error(message);
    } else {
      console.error(message, error);
    }
  },
};
