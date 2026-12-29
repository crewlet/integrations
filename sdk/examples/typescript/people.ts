// Answers the tool find_person, from two pages of the app's list.

declare const Javy: {
  IO: {
    readSync(from: number, into: Uint8Array): number;
    writeSync(to: number, bytes: Uint8Array): number;
  };
};

interface Send {
  method: string;
  url: string;
  as: string;
}

interface Result {
  result: number;
  status?: number;
  outcome?: string;
  body?: string;
  more?: boolean;
  refused?: string;
  failed?: string;
}

interface Question {
  tool: string;
  args: { name: string };
}

function say(line: object) {
  let bytes = new TextEncoder().encode(JSON.stringify(line) + "\n");
  while (bytes.length > 0) bytes = bytes.subarray(Javy.IO.writeSync(1, bytes));
}

const input = new Uint8Array(64 << 10);
let heard = new Uint8Array(0); // what came behind the last line

function join(parts: Uint8Array[]): Uint8Array {
  const all = new Uint8Array(parts.reduce((length, part) => length + part.length, 0));
  let at = 0;
  for (const part of parts) {
    all.set(part, at);
    at += part.length;
  }
  return all;
}

function hear(): any {
  const parts = [heard];
  for (;;) {
    const last = parts.pop()!;
    const end = last.indexOf(10);
    if (end >= 0) {
      heard = last.slice(end + 1);
      return JSON.parse(new TextDecoder().decode(join([...parts, last.subarray(0, end)])));
    }
    const length = Javy.IO.readSync(0, input);
    if (length <= 0) throw new Error("the engine is gone");
    parts.push(last, input.slice(0, length));
  }
}

const most = 32; // calls open at once, which the engine holds a program to

// fetch sends the requests side by side, as many as may be, and gives their answers in the
// same order.
function fetch(...requests: Send[]): Result[] {
  const answers: Result[] = [];
  for (let at = 0; at < requests.length; at += most) answers.push(...together(requests.slice(at, at + most)));
  return answers;
}

function together(requests: Send[]): Result[] {
  const answers = requests.map((_, i): Result => ({ result: i, body: "" }));
  const asked = new Map(requests.map((_, i) => [i, i]));
  requests.forEach((send, i) => say({ call: i, send }));
  for (let number = requests.length; asked.size > 0; ) {
    const result: Result = hear();
    const i = asked.get(result.result)!;
    asked.delete(result.result);
    answers[i] = { ...answers[i], ...result, body: answers[i].body! + (result.body ?? "") };
    if (result.more) {
      // A longer answer comes in pieces, and each has to be asked for.
      say({ call: number, more: i });
      asked.set(number++, i);
    }
  }
  return answers;
}

function findPerson(name: string): object {
  const pages = fetch(
    ...[1, 2].map((page) => ({
      method: "GET",
      url: `https://api.example.com/v1/people?page=${page}`,
      as: "company",
    })),
  );
  const found: string[] = [];
  for (const page of pages) {
    if (page.outcome !== "yes") {
      const why = page.refused ?? page.failed ?? `Example answered ${page.status}`;
      return { refused: { said: why } };
    }
    const people: { name: string }[] = JSON.parse(page.body!);
    found.push(...people.map((p) => p.name).filter((n) => n.toLowerCase().includes(name)));
  }
  return { output: found.join("\n") || "Nobody has that name." };
}

const { question }: { question: Question } = hear();
say({ answer: findPerson(question.args.name.toLowerCase()) });
