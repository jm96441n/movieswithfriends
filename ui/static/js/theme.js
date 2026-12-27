// Loaded in the head, before any stylesheet, so the page never paints in the wrong theme.
;(() => {
  const storageKey = 'theme'
  const systemDark = window.matchMedia('(prefers-color-scheme: dark)')

  // Storage can be blocked by the browser. The choice then only lasts for this page.
  let chosen = null

  function choice() {
    try {
      chosen = localStorage.getItem(storageKey) ?? chosen
    } catch {}
    return chosen === 'dark' || chosen === 'light' ? chosen : null
  }

  function applyTheme() {
    const theme = choice() ?? (systemDark.matches ? 'dark' : 'light')
    document.documentElement.dataset.bsTheme = theme
    document
      .getElementById('theme-toggle')
      ?.setAttribute('aria-pressed', theme === 'dark')
  }

  function toggleTheme() {
    chosen =
      document.documentElement.dataset.bsTheme === 'dark' ? 'light' : 'dark'
    try {
      localStorage.setItem(storageKey, chosen)
    } catch {}
    applyTheme()
  }

  applyTheme()
  systemDark.addEventListener('change', applyTheme)
  // The theme may have been changed in another tab, or on a later page before going back to this one
  window.addEventListener('storage', applyTheme)
  window.addEventListener('pageshow', applyTheme)

  document.addEventListener('DOMContentLoaded', () => {
    applyTheme()
    document
      .getElementById('theme-toggle')
      ?.addEventListener('click', toggleTheme)
  })
})()
