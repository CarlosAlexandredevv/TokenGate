import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AppShell } from "@/components/AppShell";
import { AuthBoundary } from "@/components/AuthBoundary";
import { THEME_STORAGE_KEY, ThemeProvider } from "@/components/ThemeProvider";

vi.mock("next/navigation", () => ({
  usePathname: () => "/",
}));

describe("App Shell & Theme (DSHELL-01..02)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    document.documentElement.setAttribute("data-theme", "dark");
  });

  it("DSHELL-01 renders exactly 4 English admin nav items and Sign out with no Sandbox link", () => {
    render(
      <ThemeProvider>
        <AuthBoundary redirectImpl={vi.fn()}>
          <AppShell>
            <div>Dashboard content</div>
          </AppShell>
        </AuthBoundary>
      </ThemeProvider>
    );

    const nav = screen.getByRole("navigation", { name: "Main navigation" });
    const links = Array.from(nav.querySelectorAll("a"));
    expect(links.map((el) => el.textContent?.trim())).toEqual([
      "Overview",
      "Logs",
      "Routes",
      "API Keys",
    ]);
    expect(links.map((el) => el.getAttribute("href"))).toEqual([
      "/",
      "/logs",
      "/routes",
      "/keys",
    ]);
    expect(screen.getByRole("button", { name: /sign out/i })).toBeInTheDocument();
    expect(screen.queryByText(/sandbox/i)).not.toBeInTheDocument();
  });

  it("DSHELL-02 defaults to dark mode, toggles to light mode, and persists preference in localStorage", () => {
    render(
      <ThemeProvider>
        <AuthBoundary redirectImpl={vi.fn()}>
          <AppShell>
            <div>Theme test</div>
          </AppShell>
        </AuthBoundary>
      </ThemeProvider>
    );

    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
    const toggleBtn = screen.getByRole("button", { name: /switch to light mode/i });
    fireEvent.click(toggleBtn);

    expect(document.documentElement.getAttribute("data-theme")).toBe("light");
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe("light");

    const backToDark = screen.getByRole("button", { name: /switch to dark mode/i });
    fireEvent.click(backToDark);

    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe("dark");
  });
});
