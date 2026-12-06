import { apiEndpoint } from "../api/client-helper";
import { sharedButtonLabel } from "../components/shared-button";

export function CleanPage(): string {
  return `${sharedButtonLabel}:${apiEndpoint}`;
}
