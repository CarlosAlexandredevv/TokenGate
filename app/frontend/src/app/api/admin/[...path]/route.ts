import { proxyAdminRequest } from "@/lib/proxy";

export const runtime = "nodejs";
export const dynamic = "force-dynamic";

type RouteContext = {
  params: Promise<{ path?: string[] }>;
};

async function handle(req: Request, context: RouteContext): Promise<Response> {
  const { path = [] } = await context.params;
  return proxyAdminRequest(req, path);
}

// Export all HTTP verbs so disallowed methods still pass through proxyAdminRequest
// and emit X-Request-Id + Cache-Control: no-store, private (DAUTH-06).
export const GET = handle;
export const POST = handle;
export const PUT = handle;
export const PATCH = handle;
export const DELETE = handle;
export const HEAD = handle;
export const OPTIONS = handle;
