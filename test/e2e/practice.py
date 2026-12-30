"""Keyboard, touch and appearance checks with the built-in practice team.

With the web dev server running, run python test/e2e/practice.py http://localhost:5173
using the same Playwright setup as smoke.py. No backend or sign-in is needed.
"""
import json
import os
import sys

from playwright.sync_api import expect, sync_playwright


BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://localhost:5173").rstrip("/")


def practice(browser, phone=False):
    page = browser.new_page(
        viewport={"width": 360 if phone else 1360, "height": 820},
        has_touch=phone, is_mobile=phone, reduced_motion="reduce" if phone else "no-preference",
    )
    entry = {"me": {"displayName": "Sam Hill", "username": "sam", "timezone": "UTC",
                    "prefs": {"theme": "dark" if phone else "light"}},
             "settings": None, "back": "/", "walk": None}
    page.set_default_timeout(5000)
    page.add_init_script(f"sessionStorage.setItem('idaten.practice', JSON.stringify({json.dumps(entry)}))")
    page.goto(BASE + "/catch-up")
    expect(page.locator(".cu-row").first).to_be_visible()
    return page


def desktop(browser):
    page = practice(browser)
    first = page.locator(".cu-main").first
    expect(page.locator(".ctx")).to_contain_text("patch dev first")
    page.get_by_role("button", name="Show channel context").click()
    expect(page.locator(".ctx .replies")).to_be_visible()
    page.get_by_role("button", name="Show thread", exact=True).click()
    expect(page.locator(".ctx")).to_contain_text("patch dev first")

    first.focus()
    page.keyboard.press("j")
    expect(page.locator(".cu-main").nth(1)).to_be_focused()
    page.keyboard.press("r")
    expect(page.locator(".ctx textarea")).to_be_focused()
    page.keyboard.press("Escape")
    expect(page.locator(".cu-main").nth(1)).to_be_focused()
    page.keyboard.press("k")
    expect(first).to_be_focused()
    page.keyboard.press("a")
    expect(page.locator(".toast")).to_have_text("Acknowledged.")
    expect(page.locator(".cu-row.on")).to_contain_text("Theo Marsh")

    page.locator(".side-row", has_text="platform-help").click()
    expect(page.locator(".ch-head .landscape")).to_be_visible()
    msg = page.locator("article.msg").first
    msg.hover()
    tools = msg.get_by_role("toolbar")
    tools.get_by_role("button", name="React", exact=True).focus()
    page.keyboard.press("ArrowRight")
    expect(tools.get_by_role("button", name="Reply in thread")).to_be_focused()
    page.keyboard.press("Escape")
    expect(msg).to_be_focused()

    for query in (">pins", ">density", ">appearance"):
        page.keyboard.press("Control+k")
        box = page.get_by_role("combobox")
        box.fill(query)
        box.press("Enter")
        if query == ">pins":
            expect(page.locator(".panel")).to_be_visible()
        elif query == ">density":
            expect(page.locator("html")).to_have_attribute("data-density", "compact")
    art = page.get_by_role("switch", name="Landscape illustrations")
    art.click()
    expect(page.locator(".landscape")).to_have_count(0)
    art.click()
    expect(page.locator(".side-scene .landscape")).to_be_visible()
    page.context.close()


def mobile(browser):
    page = practice(browser, phone=True)
    first = page.locator(".cu-main").first
    first.tap()
    action = page.get_by_role("button", name="Message actions").first
    action.tap()
    expect(page.get_by_role("menu")).to_be_visible()
    page.keyboard.press("Escape")
    page.get_by_role("button", name="Back to the list").tap()
    expect(first).to_be_focused()
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
    page.context.close()


if __name__ == "__main__":
    with sync_playwright() as playwright:
        chromium = playwright.chromium.launch(executable_path=os.getenv("CHROMIUM"))
        desktop(chromium)
        mobile(chromium)
        chromium.close()
    print("Practice UI checks passed")
