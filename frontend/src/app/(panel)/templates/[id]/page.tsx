import { Install } from "./install";

// One page for every template: the Go side serves it for any /app/templates/<id>/ and the client
// reads the id from the address (ADR 0009).
export function generateStaticParams() {
  return [{ id: "_" }];
}

export default function Page() {
  return <Install />;
}
