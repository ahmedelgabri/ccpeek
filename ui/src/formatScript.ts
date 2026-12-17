// formatScript pretty-prints a model-written script (Pi's codemode) for
// reading. Models emit these as dense one-liners — several tool calls
// crammed inside one Promise.allSettled — which nobody can scan as stored.
// A lightweight JS/TS-aware lexer formats strings, template literals,
// comments, and regexes without bundling Prettier (~600 KB). If delimiters
// are unbalanced, the raw source is returned unchanged.

const INDENT = "  ";
const REGEX_PREV_WORDS = new Set([
  "return",
  "case",
  "throw",
  "in",
  "of",
  "typeof",
  "void",
  "delete",
  "new",
  "await",
  "yield",
]);

function isIdentPart(ch: string): boolean {
  return /[A-Za-z0-9_$]/.test(ch);
}

function skipString(code: string, start: number): number {
  const quote = code[start];
  let i = start + 1;
  while (i < code.length) {
    const ch = code[i];
    if (ch === "\\") {
      i += 2;
      continue;
    }
    if (ch === quote) return i + 1;
    i++;
  }
  return -1;
}

function skipTemplate(code: string, start: number): number {
  let i = start + 1;
  while (i < code.length) {
    const ch = code[i];
    if (ch === "\\") {
      i += 2;
      continue;
    }
    if (ch === "`") return i + 1;
    if (ch === "$" && code[i + 1] === "{") {
      i += 2;
      let depth = 1;
      while (i < code.length && depth > 0) {
        const c = code[i];
        if (c === "'" || c === '"') {
          const end = skipString(code, i);
          if (end < 0) return -1;
          i = end;
          continue;
        }
        if (c === "`") {
          const end = skipTemplate(code, i);
          if (end < 0) return -1;
          i = end;
          continue;
        }
        if (c === "{") depth++;
        else if (c === "}") depth--;
        i++;
      }
      continue;
    }
    i++;
  }
  return -1;
}

function skipRegex(code: string, start: number): number {
  let i = start + 1;
  let inClass = false;
  while (i < code.length) {
    const ch = code[i];
    if (ch === "\n" || ch === "\r") return -1;
    if (ch === "\\") {
      i += 2;
      continue;
    }
    if (ch === "[") inClass = true;
    else if (ch === "]") inClass = false;
    else if (ch === "/" && !inClass) {
      i++;
      while (i < code.length && /[a-z]/i.test(code[i])) i++;
      return i;
    }
    i++;
  }
  return -1;
}

function prettyPrintJS(code: string): string {
  const trimmed = code.trim();
  if (!trimmed) return code;

  // If the script is already well-formatted across multiple lines with no
  // excessively long lines, preserve its author formatting as-is.
  const lines = trimmed.split("\n");
  if (lines.length > 3 && lines.every((l) => l.length <= 100)) {
    return trimmed;
  }

  let out = "";
  let depth = 0;
  let parenDepth = 0;
  let inForHeader = false;
  let forParenDepth = 0;
  let lastWord = "";
  let lastNonWs = "";
  let lineStart = true;

  const pushNewline = () => {
    out = out.replace(/[ \t]+$/, "");
    out += "\n" + INDENT.repeat(depth);
    lineStart = true;
  };

  const peekNonWs = (from: number): string => {
    let j = from;
    while (j < trimmed.length && /\s/.test(trimmed[j])) j++;
    return trimmed[j] ?? "";
  };

  const canStartRegex = () =>
    lastNonWs === "" ||
    "([{:;,=!&|?+-*%^~".includes(lastNonWs) ||
    REGEX_PREV_WORDS.has(lastWord);

  let i = 0;
  while (i < trimmed.length) {
    const ch = trimmed[i];
    const next = trimmed[i + 1] ?? "";

    // Whitespace: collapse runs into single space or preserve explicit blank lines.
    if (/\s/.test(ch)) {
      let newlines = 0;
      while (i < trimmed.length && /\s/.test(trimmed[i])) {
        if (trimmed[i] === "\n") newlines++;
        i++;
      }
      if (!lineStart) {
        if (newlines >= 2) {
          out = out.replace(/[ \t]+$/, "");
          out += "\n\n" + INDENT.repeat(depth);
          lineStart = true;
        } else if (newlines === 1 && (lastNonWs === ";" || lastNonWs === "}")) {
          pushNewline();
        } else if (out.length > 0 && !/[ \t\n([]$/.test(out)) {
          out += " ";
        }
      }
      continue;
    }

    // Line comment.
    if (ch === "/" && next === "/") {
      const end = trimmed.indexOf("\n", i + 2);
      const comment = end < 0 ? trimmed.slice(i) : trimmed.slice(i, end);
      out += comment;
      i = end < 0 ? trimmed.length : end + 1;
      if (i < trimmed.length) pushNewline();
      lastNonWs = "";
      lastWord = "";
      continue;
    }

    // Block comment.
    if (ch === "/" && next === "*") {
      const end = trimmed.indexOf("*/", i + 2);
      if (end < 0) return code;
      out += trimmed.slice(i, end + 2);
      i = end + 2;
      lineStart = false;
      continue;
    }

    // Strings & template literals.
    if (ch === "'" || ch === '"') {
      const end = skipString(trimmed, i);
      if (end < 0) return code;
      out += trimmed.slice(i, end);
      i = end;
      lastNonWs = ch;
      lastWord = "";
      lineStart = false;
      continue;
    }
    if (ch === "`") {
      const end = skipTemplate(trimmed, i);
      if (end < 0) return code;
      out += trimmed.slice(i, end);
      i = end;
      lastNonWs = "`";
      lastWord = "";
      lineStart = false;
      continue;
    }

    // Regex literal.
    if (ch === "/" && canStartRegex()) {
      const end = skipRegex(trimmed, i);
      if (end > i) {
        out += trimmed.slice(i, end);
        i = end;
        lastNonWs = "/";
        lastWord = "";
        lineStart = false;
        continue;
      }
    }

    // Identifier / keyword tracking (for `for (...)` and regex detection).
    if (isIdentPart(ch)) {
      let end = i + 1;
      while (end < trimmed.length && isIdentPart(trimmed[end])) end++;
      const word = trimmed.slice(i, end);
      out += word;
      if (word === "for" && peekNonWs(end) === "(") {
        inForHeader = true;
        forParenDepth = parenDepth;
      }
      lastWord = word;
      lastNonWs = word[word.length - 1];
      lineStart = false;
      i = end;
      continue;
    }

    lastWord = "";

    if (ch === "(") {
      parenDepth++;
      out += "(";
      lastNonWs = "(";
      lineStart = false;
      i++;
      continue;
    }
    if (ch === ")") {
      parenDepth--;
      if (parenDepth < 0) return code;
      if (inForHeader && parenDepth === forParenDepth) {
        inForHeader = false;
      }
      out += ")";
      lastNonWs = ")";
      lineStart = false;
      i++;
      continue;
    }

    if (ch === "{" || ch === "[") {
      const closeChar = ch === "{" ? "}" : "]";
      const after = peekNonWs(i + 1);
      if (after === closeChar) {
        // Keep empty {} or [] on one line.
        out += ch + closeChar;
        let j = i + 1;
        while (j < trimmed.length && /\s/.test(trimmed[j])) j++;
        i = j + 1;
        lastNonWs = closeChar;
        lineStart = false;
        continue;
      }
      out += ch;
      depth++;
      pushNewline();
      lastNonWs = ch;
      i++;
      continue;
    }

    if (ch === "}" || ch === "]") {
      depth--;
      if (depth < 0) return code;
      if (!lineStart) pushNewline();
      else out = out.replace(/[ \t]+$/, "") + INDENT.repeat(depth);
      out += ch;
      lastNonWs = ch;
      lineStart = false;
      i++;
      const after = peekNonWs(i);
      if (
        ch === "}" &&
        after !== "" &&
        after !== ";" &&
        after !== "," &&
        after !== ")" &&
        after !== "]" &&
        after !== "}" &&
        after !== "."
      ) {
        // Check for `else`, `catch`, `finally`, `while` keeping on same line.
        const rest = trimmed.slice(i).trimStart();
        if (!/^(?:else|catch|finally|while)\b/.test(rest)) {
          pushNewline();
        } else {
          out += " ";
        }
      }
      continue;
    }

    if (ch === ";") {
      out += ";";
      lastNonWs = ";";
      lineStart = false;
      i++;
      if (!inForHeader) {
        const after = peekNonWs(i);
        if (after !== "" && after !== "}" && after !== ")") {
          pushNewline();
        }
      } else {
        out += " ";
      }
      continue;
    }

    if (ch === ",") {
      out += ",";
      lastNonWs = ",";
      lineStart = false;
      i++;
      if (depth > 0 && parenDepth === 0) {
        pushNewline();
      } else {
        // Break long argument lists inside nested calls (e.g. Promise.allSettled([...])).
        const lastNl = out.lastIndexOf("\n");
        const curLen = out.length - (lastNl + 1);
        if (curLen >= 72) {
          pushNewline();
        } else {
          out += " ";
        }
      }
      continue;
    }

    out += ch;
    lastNonWs = ch;
    lineStart = false;
    i++;
  }

  if (depth !== 0 || parenDepth !== 0) {
    return code;
  }
  return out.trimEnd() + "\n";
}

export function formatScript(code: string): Promise<string> {
  return Promise.resolve(prettyPrintJS(code));
}
