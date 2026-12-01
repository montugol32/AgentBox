export function configuredRunDirectory(
  environment: Record<string, string | undefined> = process.env,
): string | undefined {
  return environment.REKILN_RUN_DIRECTORY ?? environment.AGENTBOX_RUN_DIRECTORY;
}
