export interface ParsedSSEFrame {
  textDelta: string;
  done: boolean;
  errorMessage?: string;
  rawEvents: string[];
}

export interface SSEBufferResult {
  remaining: string;
  frame: ParsedSSEFrame;
}

/**
 * Parses complete Server-Sent Events blocks from an arbitrary stream buffer.
 * Keeps incomplete trailing frames in `remaining` and never throws on malformed JSON.
 */
export function parseSSEBuffer(buffer: string): SSEBufferResult {
  const normalized = buffer.replace(/\r\n/g, "\n");
  const parts = normalized.split("\n\n");
  const remaining = parts.pop() ?? "";

  let textDelta = "";
  let done = false;
  let errorMessage: string | undefined;
  const rawEvents: string[] = [];

  for (const block of parts) {
    if (!block.trim()) continue;
    rawEvents.push(block);

    let eventName = "";
    const dataLines: string[] = [];

    for (const line of block.split("\n")) {
      if (line.startsWith("event:")) {
        eventName = line.slice(6).trim();
      } else if (line.startsWith("data:")) {
        dataLines.push(line.slice(5).trimStart());
      }
    }

    if (dataLines.length === 0) continue;
    const data = dataLines.join("\n").trim();

    if (data === "[DONE]") {
      done = true;
      continue;
    }

    try {
      const parsed = JSON.parse(data) as {
        choices?: Array<{ delta?: { content?: string } }>;
        error?: { message?: string; code?: string };
      };
      if (eventName === "error" || parsed.error) {
        errorMessage =
          parsed.error?.message ??
          parsed.error?.code ??
          "Stream interrupted by upstream error";
        continue;
      }
      const delta = parsed.choices?.[0]?.delta?.content;
      if (typeof delta === "string") {
        textDelta += delta;
      }
    } catch {
      // Ignore malformed JSON frames rather than crashing the streaming UI.
    }
  }

  return {
    remaining,
    frame: { textDelta, done, errorMessage, rawEvents },
  };
}
