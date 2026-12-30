import fs from "node:fs";
import path from "node:path";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useState } from "react";
import { AutoRefreshToggle } from "@/components/AutoRefreshToggle";

function setVisibility(state: DocumentVisibilityState) {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => state,
  });
  document.dispatchEvent(new Event("visibilitychange"));
}

function Harness({ onTick }: { onTick: () => void }) {
  const [enabled, setEnabled] = useState(false);
  return (
    <AutoRefreshToggle enabled={enabled} onToggle={setEnabled} onTick={onTick} />
  );
}

describe("Auto-Refresh & CI Workflow (DREF-01, DCI-01)", () => {
  afterEach(() => {
    vi.useRealTimers();
    setVisibility("visible");
  });

  it("DREF-01 polls every 30s when enabled, pauses when tab is hidden, and cleans up timers on unmount", () => {
    vi.useFakeTimers();
    setVisibility("visible");
    const tickSpy = vi.fn();

    const { unmount } = render(<Harness onTick={tickSpy} />);
    const toggle = screen.getByRole("button", { name: /auto-refresh \(30s\)/i });

    // Off by default
    act(() => {
      vi.advanceTimersByTime(60_000);
    });
    expect(tickSpy).not.toHaveBeenCalled();

    // Enable -> fires every 30s
    fireEvent.click(toggle);
    act(() => {
      vi.advanceTimersByTime(30_000);
    });
    expect(tickSpy).toHaveBeenCalledTimes(1);

    // Tab hidden -> pauses polling
    act(() => {
      setVisibility("hidden");
      vi.advanceTimersByTime(90_000);
    });
    expect(tickSpy).toHaveBeenCalledTimes(1);

    // Tab visible again -> resumes polling
    act(() => {
      setVisibility("visible");
      vi.advanceTimersByTime(30_000);
    });
    expect(tickSpy).toHaveBeenCalledTimes(2);

    // Unmount -> cleans up timers
    unmount();
    act(() => {
      vi.advanceTimersByTime(60_000);
    });
    expect(tickSpy).toHaveBeenCalledTimes(2);
  });

  it("DCI-01 defines frontend job in .github/workflows/ci.yml running npm ci, lint, typecheck, test, and build", () => {
    const ciPath = path.resolve(process.cwd(), "../../.github/workflows/ci.yml");
    const yaml = fs.readFileSync(ciPath, "utf8");

    expect(yaml).toContain("go:");
    expect(yaml).toContain("frontend:");
    expect(yaml).toContain("working-directory: app/frontend");
    expect(yaml).toContain("npm ci");
    expect(yaml).toContain("npm run lint");
    expect(yaml).toContain("npm run typecheck");
    expect(yaml).toContain("npm test");
    expect(yaml).toContain("npm run build");
  });
});
