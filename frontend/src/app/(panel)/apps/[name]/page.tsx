import { Project } from "./project";

// One page built for the placeholder name "_"; the panel serves it for every /app/apps/<name>/ and
// the client reads the real name from the address (docs/adr/0009).
export function generateStaticParams() {
  return [{ name: "_" }];
}

export default function ProjectPage() {
  return <Project />;
}
