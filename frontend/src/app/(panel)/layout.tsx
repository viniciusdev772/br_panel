"use client";

import { Gate } from "@/components/gate";
import { Shell } from "@/components/shell";

export default function PanelLayout({ children }: { children: React.ReactNode }) {
  return <Gate need="signed-in">{(s) => <Shell user={s.user}>{children}</Shell>}</Gate>;
}
