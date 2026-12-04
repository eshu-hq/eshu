// Runtime UI invariants for the Console verification CLI: zero console errors,
// zero uncaught page errors, zero HTTP 5xx. Violations accumulate for the whole
// session, so a failure on an earlier page cannot be lost by opening another.

const REDACTIONS = [
  [/\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+/gi, "$1 [redacted]"],
  [/\beyJ[\w-]+\.[\w-]+\.[\w-]+/g, "[redacted]"],
  [
    /((?:token|password|secret|api[_-]?key|cookie)["']?\s*[:=]\s*["']?)[^\s"',&;}[]+/gi,
    "$1[redacted]",
  ],
  [/((?:https?:\/\/|\/)[^\s?#"']*)\?[^\s"')]+/g, "$1?[redacted]"],
];

/** Strip credentials and query values from text before it is printed. */
export function redact(text) {
  return REDACTIONS.reduce(
    (out, [pattern, replacement]) => out.replace(pattern, replacement),
    text,
  );
}

function pathnameOf(url) {
  try {
    return new URL(url).pathname;
  } catch {
    return "<unparseable-url>";
  }
}

const delay = (ms) => new Promise((resolvePromise) => setTimeout(resolvePromise, ms));

/** Collect invariant violations and in-flight requests from a Playwright page. */
export function createInvariantRecorder() {
  const violations = [];
  const pending = new Set();
  let feature = "(no feature)";
  const record = (kind, detail) => violations.push({ kind, feature, detail: redact(detail) });

  return {
    setFeature(next) {
      feature = next;
    },
    violations: () => violations.slice(),
    pendingRequests: () =>
      [...pending].map((request) => `${request.method()} ${pathnameOf(request.url())}`),
    attach(page) {
      page.on("console", (message) => {
        if (message.type() === "error") record("console-error", message.text());
      });
      page.on("pageerror", (error) => record("page-error", error.message));
      page.on("response", (response) => {
        if (response.status() < 500) return;
        const method = response.request().method();
        record("http-5xx", `${response.status()} ${method} ${pathnameOf(response.url())}`);
      });
      page.on("request", (request) => pending.add(request));
      page.on("requestfinished", (request) => pending.delete(request));
      page.on("requestfailed", (request) => pending.delete(request));
    },
    // settle resolves true once no request has been in flight for quietMs, and
    // false if that never happens within timeoutMs.
    async settle({ quietMs = 500, timeoutMs = 15_000 } = {}) {
      const deadline = Date.now() + timeoutMs;
      let quietSince = Date.now();
      while (Date.now() < deadline) {
        if (pending.size > 0) quietSince = Date.now();
        else if (Date.now() - quietSince >= quietMs) return true;
        await delay(Math.min(25, quietMs));
      }
      return false;
    },
    // forgetPending drops requests a full navigation abandoned without an event.
    forgetPending: () => pending.clear(),
  };
}

// A bounded list: a stalled dev server can leave hundreds of module requests.
const REPORT_LIMIT = 15;

function capped(items) {
  const shown = items.slice(0, REPORT_LIMIT);
  const hidden = items.length - shown.length;
  return hidden > 0 ? [...shown, `(+${hidden} more)`] : shown;
}

// The read is time-bounded because the page being described may be hung.
async function describeSourcePill(page, readMs) {
  let timer;
  const gaveUp = new Promise((_, reject) => {
    timer = setTimeout(() => reject(new Error(`no answer in ${readMs} ms`)), readMs);
  });
  const read = page.evaluate(() => {
    const pill = document.querySelector(".source-pill");
    return pill && { className: pill.className, text: pill.textContent.trim() };
  });
  try {
    const pill = await Promise.race([read, gaveUp]);
    return pill ? `class="${pill.className}" text="${pill.text}"` : "absent";
  } catch (error) {
    return `unreadable (${error.message.split("\n")[0]})`;
  } finally {
    clearTimeout(timer);
  }
}

/** What a page that never became ready is showing and waiting on, redacted. */
export async function describeStalledPage(page, recorder, { readMs = 2_000 } = {}) {
  const pill = await describeSourcePill(page, readMs);
  const pending = capped(recorder.pendingRequests()).join(", ") || "none";
  const errors = recorder.violations().slice(-REPORT_LIMIT);
  return redact(
    [
      `  url: ${page.url()}`,
      `  source pill: ${pill}`,
      `  pending requests: ${pending}`,
      `  console and page errors:${errors.length > 0 ? `\n${formatViolations(errors)}` : " none"}`,
    ].join("\n"),
  );
}

export function formatViolations(violations) {
  return violations
    .map(({ kind, feature, detail }) => `  [${kind}] ${feature}: ${detail}`)
    .join("\n");
}
