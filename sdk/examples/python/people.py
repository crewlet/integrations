"""Answers the tool find_person, from two pages of the app's list."""

import json
import sys


def say(line):
    sys.stdout.buffer.write(json.dumps(line).encode() + b"\n")
    sys.stdout.buffer.flush()


def hear():
    return json.loads(sys.stdin.buffer.readline())


MOST = 32  # calls open at once, which the engine holds a program to


def fetch(*requests):
    """Sends the requests side by side, as many as may be, and gives their answers in order."""
    answers = []
    for at in range(0, len(requests), MOST):
        answers += together(requests[at : at + MOST])
    return answers


def together(requests):
    answers, asked = [], {}
    for i, request in enumerate(requests):
        say({"call": i, "send": request})
        answers.append({"body": ""})
        asked[i] = i
    number = len(requests)
    while asked:
        result = hear()
        i = asked.pop(result["result"])
        body = answers[i]["body"] + result.pop("body", "")
        answers[i].update(result, body=body)
        # A longer answer comes in pieces, and each has to be asked for.
        if result.get("more"):
            say({"call": number, "more": i})
            asked[number] = i
            number += 1
    return answers


def find_person(name):
    pages = fetch(
        *(
            {"method": "GET", "url": f"https://api.example.com/v1/people?page={page}", "as": "company"}
            for page in (1, 2)
        )
    )
    found = []
    for page in pages:
        if page.get("outcome") != "yes":
            why = page.get("refused") or page.get("failed") or f"Example answered {page['status']}"
            return {"refused": {"said": why}}
        found += [person["name"] for person in json.loads(page["body"]) if name in person["name"].lower()]
    return {"output": "\n".join(found) or "Nobody has that name."}


question = hear()["question"]
say({"answer": find_person(question["args"]["name"].lower())})
