import { Alert } from "@heroui/react";

/** FormError shows why an action did not happen, in the panel's own words. */
export function FormError({ message }: { message: string }) {
  if (!message) return null;
  return (
    <Alert status="danger" role="alert">
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Description>{message}</Alert.Description>
      </Alert.Content>
    </Alert>
  );
}
