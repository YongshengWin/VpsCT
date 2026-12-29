import * as React from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { post } from "@/lib/api";
import type { Node } from "@/lib/types";
import { Button, Dialog, Field, Input, Textarea, Pre, Code } from "@/components/ui";
import { useToast } from "@/components/toast";

export function ImportDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [text, setText] = React.useState("");
  const [tags, setTags] = React.useState("");
  const [preview, setPreview] = React.useState<{ format: string; proxies: Record<string, unknown>[]; errors: string[] } | null>(null);
  const parse = useMutation({ mutationFn: () => post<{ format: string; proxies: Record<string, unknown>[]; errors: string[] }>("/api/v1/nodes/parse", { text }), onSuccess: setPreview, onError: (e) => toast.fromError(e) });
  const imp = useMutation({
    mutationFn: () => post<{ created: Node[]; errors: string[] }>("/api/v1/nodes/import", { text, tags: tags.split(",").map((t) => t.trim()).filter(Boolean) }),
    onSuccess: (r) => {
      toast.success(`已导入 ${r.created.length} 个节点`, r.errors.length ? `${r.errors.length} 条解析失败` : undefined);
      qc.invalidateQueries({ queryKey: ["nodes"] });
      setText(""); setPreview(null); onClose();
    },
    onError: (e) => toast.fromError(e),
  });
  return (
    <Dialog open={open} onClose={onClose} title="批量导入节点" description="支持分享链接（每行一个）、base64 订阅内容、Clash/mihomo YAML 的 proxies。" size="md"
      footer={<><Button variant="outline" onClick={() => parse.mutate()} loading={parse.isPending} disabled={!text.trim()}>预览解析</Button><Button onClick={() => imp.mutate()} loading={imp.isPending} disabled={!text.trim()}>导入</Button></>}>
      <div className="space-y-3">
        <Textarea rows={preview ? 6 : 10} className="mono" placeholder={"vless://uuid@host:443?security=reality&sni=...#HK-1\nss://...\n🇯🇵JP = snell, host, 11831, psk = xxx, version = 5, reuse = true\n或 Clash YAML / base64"} value={text} onChange={(e) => { setText(e.target.value); setPreview(null); }} />
        <Field label="标签" hint="逗号分隔，可用于订阅按标签选节点"><Input value={tags} onChange={(e) => setTags(e.target.value)} placeholder="机场A, 家宽" /></Field>
        {preview && (
          <div>
            <p className="mb-2 text-sm">识别格式：<Code>{preview.format}</Code> · {preview.proxies.length} 个节点</p>
            <div className="max-h-64 overflow-auto rounded-xl border">
              {preview.proxies.map((p, i) => (
                <div key={i} className="flex items-center justify-between border-b px-3 py-1.5 text-sm last:border-0">
                  <span className="wrap-break-word">{String(p.name)}</span>
                  <span className="ml-2 shrink-0 text-xs text-muted-foreground">{String(p.type)} · {String(p.server)}:{String(p.port)}</span>
                </div>
              ))}
              {preview.proxies.length === 0 && <p className="p-3 text-sm text-muted-foreground">没有识别到节点</p>}
            </div>
            {preview.errors.length > 0 && <Pre className="mt-2 max-h-32 text-red-500">{preview.errors.join("\n")}</Pre>}
          </div>
        )}
      </div>
    </Dialog>
  );
}
