import { DatabaseView } from "./view";

// One page built for the placeholder name "_": the panel serves it for any database name
// (internal/server/appui.go) and the view reads the real name from the address.
export function generateStaticParams() {
  return [{ name: "_" }];
}

export default function DatabasePage() {
  return <DatabaseView />;
}
