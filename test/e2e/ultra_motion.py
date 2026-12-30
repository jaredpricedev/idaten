"""Check opt-in Ultra visuals and keyboard/touch navigation on the practice team.

With the dev server running, run python test/e2e/ultra_motion.py http://localhost:5173
using the same Chromium setup as practice.py. No server or sign-in is needed.
"""
import json
import os
import sys

from playwright.sync_api import expect, sync_playwright


BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://localhost:5173").rstrip("/")


def practice(browser, *, phone=False, **prefs):
    page = browser.new_page(
        viewport={"width": 320 if phone else 1440, "height": 720 if phone else 900},
        has_touch=phone, is_mobile=phone, reduced_motion="reduce" if phone else "no-preference",
    )
    entry = {"me": {"displayName": "Sam Hill", "username": "sam", "timezone": "UTC",
                    "prefs": {"theme": "dark" if phone else "light", **prefs}},
             "settings": None, "back": "/", "walk": None}
    page.set_default_timeout(8000)
    page.add_init_script(f"sessionStorage.setItem('idaten.practice', JSON.stringify({json.dumps(entry)}))")
    page.add_init_script("""
        window.effects = []
        document.addEventListener('animationstart', e => {
          if (/^(pan-|ultra-|star-)/.test(e.animationName)) effects.push(e.animationName)
        })
    """)
    page.goto(BASE + "/catch-up")
    expect(page.locator(".cu-main").first).to_be_visible()
    return page


def thread(page, phone=False):
    if phone:
        page.goto(BASE + "/c/00000000-0000-7000-8000-000000000022")
    else:
        page.locator(".side-row", has_text="platform-help").click()
    page.locator(".replies").first.click()
    expect(page.locator(".thread")).to_contain_text("The old one, I think.")
    return page.get_by_role("button", name="Thread constellation")


def map_and_jump(page, button):
    button.click()
    page.keyboard.press("Escape")
    expect(button).to_be_visible()
    button.click()
    first = page.get_by_role("button", name="Reply 1 by Ines Duarte")
    first.click()
    expect(first).to_have_attribute("aria-pressed", "true")
    expect(page.locator(".stars-excerpt")).to_have_text("The old one, I think.")
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
    page.get_by_role("button", name="Jump to message").click()
    expect(page.locator(".thread article.msg", has_text="The old one, I think.")).to_be_focused()


def desktop(browser):
    page = practice(browser)
    expect(page.locator(".panorama")).to_have_count(0)
    expect(thread(page)).to_have_count(0)
    assert not page.evaluate("effects")
    page.context.close()

    page = practice(browser, ultra=True)
    expect(page.locator(".ultra-banner .panorama")).to_be_visible()
    page.wait_for_function("effects.includes('pan-drift')")
    page.locator(".side-row", has_text="platform-help").click()
    msg = page.locator("article.msg").nth(1)
    msg.hover()
    msg.get_by_role("button", name="Save for later").click()
    page.wait_for_function("effects.includes('ultra-flight')")
    msg.hover()
    msg.locator(".bar-em").first.click()
    page.wait_for_function("effects.includes('ultra-ripple')")
    expect(page.locator(".ultra-flight, [data-ripple]")).to_have_count(0)
    # Receiving the same reaction from the server must not trigger it again.
    assert page.evaluate("effects.filter(e => e === 'ultra-ripple').length") == 1
    page.locator(".replies").first.click()
    map_and_jump(page, page.get_by_role("button", name="Thread constellation"))
    page.context.close()


def quiet(browser):
    page = practice(browser, ultra=True, ultraPaused=True)
    expect(page.locator(".ultra-banner .panorama")).to_be_visible()
    assert not page.evaluate("effects")
    page.context.close()

    page = practice(browser, ultra=True, incidentMode=True)
    expect(page.locator(".incident-strip")).to_be_visible()
    expect(page.locator(".ultra-banner, .panorama")).to_have_count(0)
    assert not page.evaluate("effects")
    page.context.close()

    page = practice(browser, ultra=True, phone=True)
    page.locator(".cu-main").first.tap()
    expect(page.locator(".ultra-banner .panorama")).to_be_visible()
    assert not page.evaluate("effects")
    map_and_jump(page, thread(page, phone=True))
    assert not page.evaluate("effects")
    page.context.close()


if __name__ == "__main__":
    with sync_playwright() as playwright:
        chromium = playwright.chromium.launch(executable_path=os.getenv("CHROMIUM"))
        desktop(chromium)
        quiet(chromium)
        chromium.close()
    print("Ultra motion checks passed")
