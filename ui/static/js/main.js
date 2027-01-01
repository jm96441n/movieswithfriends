document.addEventListener('DOMContentLoaded', () => {
  addForgetPagesListener()
  addCloseRestoredOverlaysListener()
  addSearchTextToSavedPagesListener()
  addStopSearchOnBackListener()
  reopenRejectedFormOnBack()
  addFormValidationEventListener()
  focusServerError()
  addEditedFieldListener()
  addEventListenerForPasswordVisibilityToggle()
  addAddPartyModalAfterSwapListener()
  addListenerForMovieAddedToPartiesEvent()
  addHtmxRedirectListener()
  addHtmxErrorAlertListener()
  addAlertCloseListener()
  addNotificationMenuListeners()
  addInviteStatusListeners()
  addInviteLinkListeners()
  openInviteDialogFromLink()
})

// htmx keeps copies of pages in localStorage, and going back would show them after the user has logged out or their login
// has expired. Without a copy, htmx requests the page again
function addForgetPagesListener() {
  forgetPagesOfLoggedInUser()
  // Going back can replace a page of the user with one without a login, and htmx saves the old one first
  document.body.addEventListener(
    'htmx:historyRestore',
    forgetPagesOfLoggedInUser
  )
}

function forgetPagesOfLoggedInUser() {
  if (document.querySelector('form[action="/logout"]')) {
    return
  }
  try {
    localStorage.removeItem('htmx-history-cache')
  } catch {
    // The browser blocks storage, so htmx has not saved anything either
  }
}

// The copies that htmx saves can have an open menu or dialog, which Bootstrap does not close, because it does not know the
// restored elements. Closing them before htmx saves would also close them for a user who is still on the page, because a
// late search response saves it too
function addCloseRestoredOverlaysListener() {
  let lastOpened = null
  document.body.addEventListener('show.bs.modal', function (evt) {
    lastOpened = evt.target
  })

  document.body.addEventListener('htmx:historyRestore', function () {
    // While the backdrop fades in, Bootstrap cannot cancel opening a dialog, and it puts one that is gone back on the page.
    // Without the fade, the dialog closes again before the browser draws it
    const old = lastOpened
    old?.classList.remove('fade')
    old?.addEventListener('shown.bs.modal', () => {
      bootstrap.Modal.getInstance(old).hide()
      old.remove()
    })

    document
      .querySelectorAll('[data-bs-toggle="dropdown"].show')
      .forEach((toggle) =>
        bootstrap.Dropdown.getOrCreateInstance(toggle).hide()
      )

    // Bootstrap can only close a dialog that it has opened itself, so this undoes what opening one has changed
    for (const dialog of document.querySelectorAll('.modal')) {
      dialog.classList.remove('show')
      dialog.style.removeProperty('display')
      dialog.removeAttribute('aria-modal')
      dialog.removeAttribute('role')
    }
    document
      .querySelectorAll('.modal-backdrop')
      .forEach((backdrop) => backdrop.remove())
    // htmx only replaces what is in the body, so the page that was left can have locked it
    document.body.classList.remove('modal-open')
    document.body.style.removeProperty('overflow')
    for (const element of document.querySelectorAll(
      'body, .sticky-top, .fixed-bottom'
    )) {
      element.style.removeProperty('padding-right')
      element.style.removeProperty('margin-right')
    }
  })
}

// htmx saves the HTML of the page, which does not have the text that the user has typed. The URL has the search of the
// results, while the user may already be typing the next one. Setting the text only when htmx restores the page would be
// too late: htmx has then noted an empty box, and would not search when the user clears it
function addSearchTextToSavedPagesListener() {
  document.body.addEventListener('htmx:beforeHistorySave', function (evt) {
    const { searchParams } = new URL(evt.detail.path, location.origin)
    // The attribute does not change what a user who is still on the page sees in the box
    document
      .querySelector('input[name="search"]')
      ?.setAttribute('value', searchParams.get('search') ?? '')
  })
}

// When the user goes back, stops the search that is still running. Otherwise its response would push the URL of that search,
// but htmx would put the results into the page that the user has left. An earlier page that htmx is still requesting is
// stopped too, because it would replace the page that the user has gone to since. If htmx cannot get the page, the browser
// loads it, because htmx would keep the old page under the new URL
function addStopSearchOnBackListener() {
  const isSearch = (evt) => evt.detail.elt.matches('input[name="search"]')
  let search = null
  let restoring = null

  document.body.addEventListener('htmx:beforeSend', function (evt) {
    if (isSearch(evt)) {
      search = evt.detail.xhr
    }
  })

  document.body.addEventListener('htmx:historyRestore', function (evt) {
    // With cacheMiss, this is the page that htmx has requested, so there is no earlier one
    if (!evt.detail.cacheMiss) {
      restoring?.abort()
    }
    // A request that has failed sends no abort event
    restoring = null
    // Aborting a search that has already ended does nothing
    search?.abort()
  })

  // Without a copy of the page, htmx requests it, and the old page stays until the response arrives
  document.body.addEventListener('htmx:historyCacheMiss', function (evt) {
    const { xhr } = evt.detail
    restoring?.abort()
    restoring = xhr
    const end = () => {
      if (restoring === xhr) {
        restoring = null
      }
    }
    // After a failure, searches stay blocked until the page is loaded, because they would change the URL
    xhr.addEventListener('load', () => {
      if (xhr.status >= 400) {
        location.reload()
      } else {
        end()
      }
    })
    xhr.addEventListener('error', () => location.reload())
    xhr.addEventListener('abort', end)
    search?.abort()
  })

  let unfinished = false
  window.addEventListener('beforeunload', () => {
    // Stays set when the user clicks a second time, which finds no request any more
    unfinished ||= Boolean(restoring)
    // Reloading after a late failure would cancel the page that the user is opening
    restoring?.abort()
  })
  // The browser may have kept the page in memory, still with the old content under the new URL
  window.addEventListener('pageshow', (evt) => {
    if (evt.persisted && unfinished) {
      location.reload()
    }
  })

  // Until the page is there, htmx would still send a search that was waiting for the delay of the box or for the search
  // before it
  document.body.addEventListener('htmx:beforeRequest', function (evt) {
    if (restoring && isSearch(evt)) {
      evt.preventDefault()
    }
  })
}

// A form with errors is the response to a POST, which the browser may not store. Going back to it would show an error of the
// browser, so its place in the history gets the address of the form instead
function reopenRejectedFormOnBack() {
  const form = document.querySelector('form[data-page-url]')
  if (form) {
    history.replaceState(history.state, '', form.dataset.pageUrl)
  }
}

// The party cards link to the dialog on the party page, which only the owner's page has
function openInviteDialogFromLink() {
  if (location.hash !== '#inviteModal') {
    return
  }
  // Otherwise the dialog would open again on reload, or when the user comes back to the page
  history.replaceState(history.state, '', location.pathname + location.search)
  // A click, so that Bootstrap moves the focus to the button when the dialog is closed
  document.querySelector('[data-bs-target="#inviteModal"]')?.click()
}

// The status is about the last invite or revocation, and outside the parts that the next response replaces
function addInviteStatusListeners() {
  const clear = () => document.getElementById('inviteStatus')?.replaceChildren()

  document.body.addEventListener('htmx:beforeSend', function (evt) {
    if (
      ['invite-modal-body', 'pending-invites'].includes(evt.detail.target.id)
    ) {
      clear()
    }
  })
  // Not when the dialog closes, because a late response could still fill the status after that
  document.body.addEventListener('show.bs.modal', function (evt) {
    if (evt.target.id === 'inviteModal') {
      clear()
    }
  })
}

function addInviteLinkListeners() {
  showInviteLinkAddress()

  document.body.addEventListener('htmx:afterSwap', function (evt) {
    if (evt.detail.target.id !== 'invite-link') {
      return
    }
    showInviteLinkAddress()
    // The clicked button is gone, and the focus with it
    const input = document.getElementById('inviteLinkAddress')
    // Selecting the text does not move the focus in every browser
    input?.focus()
    input?.select()
  })

  // On the document, because htmx replaces the button
  document.addEventListener('click', async function (evt) {
    if (!evt.target.closest('#copyInviteLink')) {
      return
    }
    const status = document.getElementById('inviteLinkStatus')
    // Screen readers only announce a change
    status.textContent = ''
    status.textContent = (await copyInviteLink())
      ? 'Link copied'
      : 'Could not copy the link. Select it and copy it yourself.'
  })
}

// Only the browser knows the address under which people reach the app
function showInviteLinkAddress() {
  const input = document.getElementById('inviteLinkAddress')
  if (input) {
    input.value = location.origin + input.dataset.path
  }
}

async function copyInviteLink() {
  const input = document.getElementById('inviteLinkAddress')
  try {
    await navigator.clipboard.writeText(input.value)
    return true
  } catch {
    // Without HTTPS there is no clipboard, and the browser can refuse access to it. This older way may still work
    input.focus()
    input.select()
    return document.execCommand('copy')
  }
}

function addAddPartyModalAfterSwapListener() {
  let opener = null
  let closing = null

  // Not htmx.on: it waits for the window load event, so clicks made while
  // images are still loading would never open the modal
  document.body.addEventListener('htmx:afterSwap', function (evt) {
    if (evt.detail.target.id !== 'addToPartyModalContainer') {
      return
    }
    opener = evt.detail.requestConfig.elt
    const dialog = document.getElementById('addToPartiesModal')
    const show = () => bootstrap.Modal.getOrCreateInstance(dialog).show()
    // Bootstrap does not open a dialog properly while it is still closing
    if (closing === dialog) {
      dialog.addEventListener('hidden.bs.modal', show, { once: true })
    } else {
      show()
    }
  })

  document.body.addEventListener('hide.bs.modal', function (evt) {
    closing = evt.target
  })

  document.body.addEventListener('hidden.bs.modal', function (evt) {
    closing = null
    // Bootstrap only does this for buttons with data-bs-toggle
    if (evt.target.id === 'addToPartiesModal') {
      opener?.focus()
    }
  })
}

function addListenerForMovieAddedToPartiesEvent() {
  document.body.addEventListener('MovieAddedToParties', function (evt) {
    const modal = bootstrap.Modal.getInstance(
      document.getElementById('addToPartiesModal')
    )
    if (modal) {
      modal.hide()
    }
  })
}

// When a response opens another page, stops the requests that are still running. Otherwise a second redirect would load
// that page again, without the message that the first load has used up, or a late cookie would bring the message back.
// Later requests are sent as usual, because the user can cancel the redirect and stay on the page
function addHtmxRedirectListener() {
  const running = new Set()
  let redirecting = null

  // htmx sends the next queued request of the element as soon as it has followed the redirect
  document.body.addEventListener('htmx:beforeRequest', function (evt) {
    if (redirecting) {
      evt.preventDefault()
    }
  })

  document.body.addEventListener('htmx:beforeSend', function (evt) {
    const { xhr } = evt.detail
    running.add(xhr)

    // Not htmx:beforeOnLoad, which does not get here if another response has replaced the element. This event is also
    // before htmx follows the redirect
    xhr.addEventListener('readystatechange', () => {
      if (
        xhr.readyState !== XMLHttpRequest.DONE ||
        xhr.getResponseHeader('HX-Redirect') === null
      ) {
        return
      }
      redirecting = xhr
      running.delete(xhr)
      running.forEach((other) => other.abort())
    })

    xhr.addEventListener('loadend', () => {
      running.delete(xhr)
      if (redirecting === xhr) {
        redirecting = null
      }
    })
  })
}

// htmx ignores error responses, so without this a failed click does nothing visible
function addHtmxErrorAlertListener() {
  // Requests made on page load have no triggering event, and nobody waits for them. The profile page's refresh after
  // accepting an invitation is not a user action either: the accept itself worked, so there is nothing to try again.
  // The notification menu shows its own error
  const isUserAction = (evt) => {
    const trigger = evt.detail.requestConfig.triggeringEvent
    return (
      Boolean(trigger) &&
      trigger.type !== 'InvitationAccepted' &&
      !isNotificationListRequest(evt)
    )
  }

  // The newest request of each element and of each action, until it ends. An older one then finds another or none
  const newest = new Map()
  let failure = { shownAt: 0, keys: [] }

  // Not htmx:afterRequest, htmx:sendError and htmx:timeout, which do not get here if another response has replaced the
  // element. An aborted request shows no alert, because another response is opening a new page or the user has gone back
  document.body.addEventListener('htmx:beforeSend', function (evt) {
    if (!isUserAction(evt)) {
      return
    }
    const { elt, xhr, requestConfig } = evt.detail
    const { verb, path, parameters, triggeringEvent } = requestConfig
    const keys = [elt, JSON.stringify([verb, path, parameters])]
    keys.forEach((key) => newest.set(key, xhr))

    // Only an action after the alert, or the next request of what failed, removes it. A success could belong to another
    // request, and htmx sends queued and delayed requests some time after the action
    if (
      triggeringEvent.timeStamp > failure.shownAt ||
      keys.some((key) => failure.keys.includes(key))
    ) {
      document.getElementById('htmx-error')?.remove()
    }

    for (const name of ['load', 'error', 'timeout']) {
      xhr.addEventListener(name, () => {
        // If the user has tried again, only the result of the newer request counts. After a double click, htmx has
        // already sent the second request here
        const replaced = keys.some((key) => newest.get(key) !== xhr)
        // The status is 0 when no response arrived
        if (!replaced && (xhr.status === 0 || xhr.status >= 400)) {
          // Not looked up earlier: the dialog may show another form by now, and then the alert does not belong in it
          showHtmxErrorAlert(elt.closest('.modal'))
          failure = { shownAt: performance.now(), keys }
        }
      })
    }
    xhr.addEventListener('loadend', () => {
      for (const key of keys) {
        if (newest.get(key) === xhr) {
          newest.delete(key)
        }
      }
    })
  })
}

function isNotificationListRequest(evt) {
  return evt.detail.elt.id === 'notification-bell-btn'
}

// Finds the list when it is needed, because htmx replaces the menu when it restores a page from its history
function addNotificationMenuListeners() {
  const showText = (html) => {
    document.getElementById('notifications-list').innerHTML = `<li>${html}</li>`
  }

  document.body.addEventListener('htmx:beforeRequest', function (evt) {
    if (isNotificationListRequest(evt)) {
      showText('<span class="dropdown-item-text text-muted">Loading...</span>')
    }
  })

  document.body.addEventListener('htmx:afterRequest', function (evt) {
    // The status is 0 when no response arrived
    const { status } = evt.detail.xhr
    if (isNotificationListRequest(evt) && (status === 0 || status >= 400)) {
      showText(
        '<span class="dropdown-item-text" role="alert">Could not load notifications. Close this menu and open it to try again.</span>'
      )
    }
  })

  // Bootstrap uses the arrow keys to move between menu items, which this list does not have, and stops them from
  // scrolling. It listens on the document while the event is on its way to the list, so only the window is early enough
  window.addEventListener(
    'keydown',
    function (evt) {
      if (
        evt.target.id === 'notifications-list' &&
        (evt.key === 'ArrowUp' || evt.key === 'ArrowDown')
      ) {
        evt.stopPropagation()
      }
    },
    true
  )
}

// Shows the alert in the dialog that the request came from, if it is still open: screen readers ignore the page behind it
function showHtmxErrorAlert(dialog) {
  document.getElementById('htmx-error')?.remove()

  const alert = document.createElement('div')
  alert.id = 'htmx-error'
  alert.className = 'alert alert-danger alert-dismissible'
  alert.setAttribute('role', 'alert')
  alert.innerHTML =
    'Something went wrong, please try again. <button type="button" class="btn-close" data-bs-dismiss="alert" aria-label="Close"></button>'

  if (dialog?.isConnected && dialog.classList.contains('show')) {
    alert.classList.add('m-3')
    dialog.querySelector('.modal-body').after(alert)
    alert.scrollIntoView({ block: 'nearest' })
    // Otherwise it would still be there when the dialog is opened again
    dialog.addEventListener('hidden.bs.modal', () => alert.remove(), {
      once: true,
    })
    return
  }

  alert.classList.add(
    'position-fixed',
    'top-0',
    'start-50',
    'translate-middle-x',
    'mt-3'
  )
  // Above an open modal
  alert.style.zIndex = '1090'
  document.body.append(alert)
}

// Closing an alert removes its button, and the focus with it. Only the Close button sends this event, not alert.remove()
function addAlertCloseListener() {
  document.body.addEventListener('close.bs.alert', function (evt) {
    // An open dialog keeps the focus inside, also when the alert is on the page. Its email field would open the keyboard
    // of a phone, so the dialog itself gets the focus, as when it opens
    const dialog =
      evt.target.closest('.modal') ?? document.querySelector('.modal.show')
    if (dialog) {
      dialog.focus({ preventScroll: true })
      return
    }

    const main = document.querySelector('main')
    // Not in the HTML: every click on the page would then focus <main>, and Tab would start at the top again
    main.setAttribute('tabindex', '-1')
    main.addEventListener('blur', () => main.removeAttribute('tabindex'), {
      once: true,
    })
    main.focus({ preventScroll: true })
  })

  // The copies that htmx saves can have the attribute, but not the listener that removes it
  document.body.addEventListener('htmx:historyRestore', function () {
    document.querySelector('main').removeAttribute('tabindex')
  })
}

function addFormValidationEventListener() {
  'use strict'

  // Fetch all the forms we want to apply custom Bootstrap validation styles to
  var forms = document.querySelectorAll('.needs-validation')

  // Loop over them and prevent submission
  Array.prototype.slice.call(forms).forEach(function (form) {
    form.addEventListener(
      'submit',
      function (event) {
        if (!form.checkValidity()) {
          event.preventDefault()
          event.stopPropagation()
        }

        form.classList.add('was-validated')
        linkErrorMessages(form)
        if (event.defaultPrevented) {
          focusFirstInvalidField(form)
        }
      },
      false
    )
  })
}

// Screen readers do not reliably read an error that is in the page from the start, unless it gets the focus
function focusServerError() {
  // After Back, the browser can show a stored page with an old error. A reload only repeats an error that the user already got
  const [navigation] = performance.getEntriesByType('navigation')
  if (navigation?.type !== 'navigate') {
    return
  }
  document.querySelector('[data-focus-on-load]')?.focus()
  focusFirstInvalidField(document)
}

// Screen readers read the field with its message when it gets the focus, so the message has to be linked before
function focusFirstInvalidField(parent) {
  const field = parent.querySelector('[aria-invalid="true"]')
  field?.focus({ preventScroll: true })
  // focus() alone may leave a part of it under the top or bottom bar. The scroll-margin in main.css leaves room for them
  field?.scrollIntoView({ block: 'nearest' })
}

// The server's verdict is about the value it received, so it is removed when the user edits the field.
// On the document, because htmx replaces the invite form
function addEditedFieldListener() {
  document.addEventListener('input', function (evt) {
    if (evt.target.form) {
      removeServerVerdict(evt.target)
      linkErrorMessages(evt.target.form)
    }
  })

  // After Back or a reload, the browser may put the edited values into the page as the server sent it.
  // It does not do that with passwords, but a password manager may have filled them in
  window.addEventListener('pageshow', function () {
    for (const input of document.querySelectorAll('.is-invalid, .is-valid')) {
      if (input.type !== 'password' && input.value !== input.defaultValue) {
        removeServerVerdict(input)
        linkErrorMessages(input.form)
      }
    }
  })
}

function removeServerVerdict(input) {
  // The server's message still fits while the browser also finds the value too long
  if (input.validity.tooLong) {
    return
  }
  input.classList.remove('is-invalid', 'is-valid')
  const feedback = document.getElementById(`${input.id}Feedback`)
  if (feedback?.dataset.browserMessage) {
    feedback.textContent = feedback.dataset.browserMessage
  }
}

// Tells screen readers which fields are invalid and links their error messages.
// Only visible messages are linked, because linked text is read even when hidden
function linkErrorMessages(form) {
  // Until then, only the errors from the server are visible
  const validated = form.classList.contains('was-validated')

  for (const input of form.querySelectorAll('input')) {
    const feedbackID = `${input.id}Feedback`
    if (!document.getElementById(feedbackID)) {
      continue
    }

    const invalid =
      (validated && !input.validity.valid) ||
      input.classList.contains('is-invalid')
    const describedBy = (input.getAttribute('aria-describedby') ?? '')
      .split(' ')
      .filter((id) => id && id !== feedbackID)
    if (invalid) {
      describedBy.unshift(feedbackID)
    }

    input.setAttribute('aria-invalid', invalid)
    if (describedBy.length > 0) {
      input.setAttribute('aria-describedby', describedBy.join(' '))
    } else {
      input.removeAttribute('aria-describedby')
    }
  }
}

function addEventListenerForPasswordVisibilityToggle() {
  const pwField = document.getElementById('togglePassword')
  if (pwField == null) {
    return
  }

  pwField.addEventListener('click', function () {
    const password = document.getElementById('password')
    const icon = this.querySelector('i')

    if (password.type === 'password') {
      password.type = 'text'
      icon.classList.remove('fa-eye')
      icon.classList.add('fa-eye-slash')
    } else {
      password.type = 'password'
      icon.classList.remove('fa-eye-slash')
      icon.classList.add('fa-eye')
    }
    // The label stays the same, because screen readers announce the pressed state with it
    this.setAttribute('aria-pressed', password.type === 'text')
  })
}
