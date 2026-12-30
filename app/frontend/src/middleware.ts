import { NextResponse, type NextRequest } from "next/server";
import {
  SESSION_COOKIE_NAME,
  shouldUseSecureCookie,
  unsealSession,
} from "@/lib/session";

const PROTECTED_PREFIXES = ["/", "/logs", "/routes", "/keys"];

function isProtectedPage(pathname: string): boolean {
  if (pathname === "/") return true;
  return PROTECTED_PREFIXES.some(
    (prefix) => prefix !== "/" && (pathname === prefix || pathname.startsWith(`${prefix}/`))
  );
}

export async function middleware(request: NextRequest) {
  const { pathname } = request.nextUrl;

  if (!isProtectedPage(pathname)) {
    return NextResponse.next();
  }

  const token = request.cookies.get(SESSION_COOKIE_NAME)?.value;
  if (!token) {
    const loginUrl = new URL("/login", request.url);
    const resp = NextResponse.redirect(loginUrl, 307);
    resp.headers.set("Cache-Control", "no-store, private");
    return resp;
  }

  // In production, SESSION_SECRET is guaranteed shared across Edge and Node runtimes.
  // In local dev without SESSION_SECRET, the Node Server Component layout performs full AES-GCM verification.
  if (process.env.SESSION_SECRET || process.env.NODE_ENV === "production") {
    const session = await unsealSession(token);
    if (!session) {
      const loginUrl = new URL("/login", request.url);
      const resp = NextResponse.redirect(loginUrl, 307);
      resp.headers.set("Cache-Control", "no-store, private");
      resp.cookies.set(SESSION_COOKIE_NAME, "", {
        httpOnly: true,
        sameSite: "lax",
        path: "/",
        maxAge: 0,
        secure: shouldUseSecureCookie(request),
      });
      return resp;
    }
  }

  const resp = NextResponse.next();
  resp.headers.set("Cache-Control", "no-store, private");
  resp.headers.set("Pragma", "no-cache");
  return resp;
}

export const config = {
  matcher: ["/", "/logs/:path*", "/routes/:path*", "/keys/:path*"],
};
