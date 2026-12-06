// A mail stand-in: a minimal SMTP server that keeps every message the server under test sends,
// and a small HTTP endpoint that hands them to the tests (which run in other processes).
// The server is configured with `auth.smtp.host/port` pointing here, plain SMTP, no login.

import { createServer as createHttpServer, type Server as HttpServer } from "node:http";
import { createServer as createTcpServer, type Server as TcpServer, type Socket } from "node:net";
import { once } from "node:events";

export interface Mail {
  from: string;
  to: string[];
  subject: string;
  text: string;
  headers: Record<string, string>;
}

export interface MailSink {
  smtpPort: number;
  controlUrl: string;
  close(): Promise<void>;
}

/** Start the SMTP stand-in and its HTTP endpoint on free loopback ports. */
export async function startMailSink(): Promise<MailSink> {
  const mails: Mail[] = [];
  const smtp = createTcpServer((socket) => smtpSession(socket, (mail) => mails.push(mail)));
  smtp.listen(0, "127.0.0.1");
  await once(smtp, "listening");
  const control = createHttpServer((request, response) => {
    const url = new URL(request.url ?? "/", "http://sink");
    const to = (url.searchParams.get("to") ?? "").toLowerCase();
    const found = mails.filter((mail) => !to || mail.to.some((rcpt) => rcpt.toLowerCase() === to));
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify(found));
  });
  control.listen(0, "127.0.0.1");
  await once(control, "listening");
  return {
    smtpPort: portOf(smtp),
    controlUrl: `http://127.0.0.1:${portOf(control)}`,
    close: async () => {
      await Promise.all([closeServer(smtp), closeServer(control)]);
    },
  };
}

function portOf(server: TcpServer | HttpServer): number {
  const address = server.address();
  if (address === null || typeof address === "string") throw new Error("no port");
  return address.port;
}

async function closeServer(server: TcpServer | HttpServer): Promise<void> {
  if ("closeAllConnections" in server) server.closeAllConnections();
  await new Promise<void>((resolve) => server.close(() => resolve()));
}

/** One SMTP conversation: EHLO, MAIL, RCPT, DATA, QUIT (enough for Python's smtplib). */
function smtpSession(socket: Socket, deliver: (mail: Mail) => void): void {
  let buffer = "";
  let inData = false;
  let data: string[] = [];
  let from = "";
  let to: string[] = [];
  const reply = (line: string) => socket.write(`${line}\r\n`);
  reply("220 blackbox SMTP stand-in");
  socket.setEncoding("latin1");
  socket.on("error", () => socket.destroy());
  socket.on("data", (chunk: string) => {
    buffer += chunk;
    let end = buffer.indexOf("\r\n");
    while (end >= 0) {
      const line = buffer.slice(0, end);
      buffer = buffer.slice(end + 2);
      end = buffer.indexOf("\r\n");
      if (inData) {
        if (line === ".") {
          inData = false;
          deliver(parseMail(from, to, data.join("\r\n")));
          from = "";
          to = [];
          data = [];
          reply("250 kept");
        } else {
          data.push(line.startsWith("..") ? line.slice(1) : line);
        }
        continue;
      }
      const command = line.slice(0, 4).toUpperCase();
      if (command === "EHLO" || command === "HELO") reply("250 blackbox");
      else if (command === "MAIL") {
        from = addressIn(line);
        reply("250 ok");
      } else if (command === "RCPT") {
        to.push(addressIn(line));
        reply("250 ok");
      } else if (command === "DATA") {
        inData = true;
        reply("354 go on");
      } else if (command === "QUIT") {
        reply("221 bye");
        socket.end();
      } else reply("250 ok");
    }
  });
}

function addressIn(line: string): string {
  const match = /<([^>]*)>/.exec(line);
  return match?.[1] ?? "";
}

interface Part {
  headers: Record<string, string>;
  body: string; // raw, as sent (latin1: one character per byte)
}

/** Split a message or part into its headers (unfolded, lower-case names) and its body. */
function splitPart(raw: string): Part {
  const split = raw.indexOf("\r\n\r\n");
  const head = split >= 0 ? raw.slice(0, split) : raw;
  const body = split >= 0 ? raw.slice(split + 4) : "";
  const headers: Record<string, string> = {};
  for (const line of head.replace(/\r\n[ \t]+/g, " ").split("\r\n")) {
    const colon = line.indexOf(":");
    if (colon > 0) headers[line.slice(0, colon).trim().toLowerCase()] = line.slice(colon + 1).trim();
  }
  return { headers, body };
}

/** A parameter of a header value, e.g. `boundary` of Content-Type. */
function parameter(value: string, name: string): string {
  const match = new RegExp(`;\\s*${name}="?([^";]+)"?`, "i").exec(value);
  return match?.[1] ?? "";
}

/** The leaf parts of a message: the parts of every multipart/*, recursively. */
function leaves(part: Part): Part[] {
  const type = part.headers["content-type"] ?? "text/plain";
  const boundary = parameter(type, "boundary");
  if (!/^multipart\//i.test(type) || !boundary) return [part];
  const sections = part.body.split(`--${boundary}`).slice(1);
  const inner = sections.filter((section) => !section.startsWith("--")); // "--boundary--" ends it
  return inner.flatMap((section) => leaves(splitPart(section.replace(/^\r\n/, ""))));
}

/** The text of a leaf part, its transfer encoding and charset undone. */
function decodePart(part: Part): string {
  const encoding = (part.headers["content-transfer-encoding"] ?? "7bit").toLowerCase();
  const charset = parameter(part.headers["content-type"] ?? "", "charset").toLowerCase() || "utf-8";
  let bytes: Buffer;
  if (encoding === "base64") bytes = Buffer.from(part.body.replace(/\s+/g, ""), "base64");
  else if (encoding === "quoted-printable") bytes = quotedPrintable(part.body);
  else bytes = Buffer.from(part.body, "latin1");
  return new TextDecoder(charset === "us-ascii" ? "utf-8" : charset).decode(bytes);
}

function quotedPrintable(body: string): Buffer {
  const joined = body.replace(/=\r\n/g, "");
  const text = joined.replace(/=([0-9A-Fa-f]{2})/g, (_all, hex: string) => String.fromCharCode(parseInt(hex, 16)));
  return Buffer.from(text, "latin1");
}

/** A header with RFC 2047 encoded words (`=?utf-8?B?…?=`, `=?utf-8?Q?…?=`) decoded. */
export function decodeHeader(value: string): string {
  return value
    .replace(/\?=\s+=\?/g, "?==?") // spaces between encoded words do not count
    .replace(/=\?([^?]+)\?([BbQq])\?([^?]*)\?=/g, (_all, charset: string, kind: string, text: string) => {
      const bytes =
        kind.toUpperCase() === "B"
          ? Buffer.from(text, "base64")
          : quotedPrintable(text.replace(/_/g, " "));
      return new TextDecoder(charset.toLowerCase()).decode(bytes);
    });
}

/** A message as the tests see it: headers, and the text of its text/plain part (or, without
 * one, of its text/html part), whether it came as one part or as multipart/alternative. */
export function parseMail(from: string, to: string[], raw: string): Mail {
  const message = splitPart(raw);
  const parts = leaves(message);
  const typeOf = (part: Part) => (part.headers["content-type"] ?? "text/plain").toLowerCase();
  const plain = parts.find((part) => typeOf(part).startsWith("text/plain"));
  const html = parts.find((part) => typeOf(part).startsWith("text/html"));
  const text = plain ? decodePart(plain) : html ? decodePart(html) : "";
  const headers = Object.fromEntries(
    Object.entries(message.headers).map(([name, value]) => [name, decodeHeader(value)]),
  );
  return { from, to, subject: headers.subject ?? "", text, headers };
}

/** The mails sent to `to` whose subject contains `subject`, waiting up to `timeoutMs` for one. */
export async function waitForMail(
  controlUrl: string,
  to: string,
  subject: string,
  options: { count?: number; timeoutMs?: number } = {},
): Promise<Mail[]> {
  const count = options.count ?? 1;
  const deadline = Date.now() + (options.timeoutMs ?? 15_000);
  for (;;) {
    const response = await fetch(`${controlUrl}/?to=${encodeURIComponent(to)}`);
    const found = ((await response.json()) as Mail[]).filter((mail) => mail.subject.includes(subject));
    if (found.length >= count) return found;
    if (Date.now() > deadline) {
      throw new Error(`no mail "${subject}" to ${to} within the time (found ${found.length})`);
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
}

/** All mails sent to `to` so far. */
export async function mailsTo(controlUrl: string, to: string): Promise<Mail[]> {
  const response = await fetch(`${controlUrl}/?to=${encodeURIComponent(to)}`);
  return (await response.json()) as Mail[];
}

/** The one-time token in a mail's link (`…#token=…`). */
export function tokenIn(mail: Mail, page: string): string {
  const match = new RegExp(`https?://\\S+/${page}#token=([A-Za-z0-9_-]+)`).exec(mail.text);
  if (!match?.[1]) throw new Error(`no /${page}#token= link in the mail: ${mail.text}`);
  return match[1];
}
