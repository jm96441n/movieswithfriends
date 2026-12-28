document.addEventListener('DOMContentLoaded', () => {
  addFormValidationEventListener()
  addEventListenerForPasswordVisibilityToggle()
  addAddPartyModalAfterSwapListener()
  addListenerForMovieAddedToPartiesEvent()
  addHtmxRedirectListener()
  addHtmxErrorAlertListener()
  addNotificationMenuListeners()
})

function addAddPartyModalAfterSwapListener() {
  // Not htmx.on: it waits for the window load event, so clicks made while
  // images are still loading would never open the modal
  document.body.addEventListener('htmx:afterSwap', function (evt) {
    if (evt.detail.target.id === 'addToPartyModalContainer') {
      const modalElement = document.getElementById('addToPartiesModal')
      if (modalElement) {
        const modal = new bootstrap.Modal(modalElement)
        modal.show()
      }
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

  document.body.addEventListener('htmx:afterRequest', function (evt) {
    if (!isUserAction(evt)) {
      return
    }
    document.getElementById('htmx-error')?.remove()
    if (evt.detail.xhr.status >= 400) {
      showHtmxErrorAlert(evt.detail.elt)
    }
  })

  // No response arrived. htmx sends these after htmx:afterRequest
  for (const name of ['htmx:sendError', 'htmx:timeout']) {
    document.body.addEventListener(name, function (evt) {
      if (isUserAction(evt)) {
        showHtmxErrorAlert(evt.detail.elt)
      }
    })
  }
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

// Shows the alert in the open dialog that contains the element, if there is one: screen readers ignore the page behind it
function showHtmxErrorAlert(elt) {
  const alert = document.createElement('div')
  alert.id = 'htmx-error'
  alert.className = 'alert alert-danger alert-dismissible'
  alert.setAttribute('role', 'alert')
  alert.innerHTML =
    'Something went wrong, please try again. <button type="button" class="btn-close" data-bs-dismiss="alert" aria-label="Close"></button>'

  const dialog = elt.closest('.modal.show')
  if (dialog) {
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
      },
      false
    )

    form.addEventListener('input', function () {
      if (form.classList.contains('was-validated')) {
        linkErrorMessages(form)
      }
    })
  })
}

// Tells screen readers which fields are invalid and links their error messages.
// Only visible messages are linked, because linked text is read even when hidden
function linkErrorMessages(form) {
  for (const input of form.querySelectorAll('input')) {
    const feedbackID = `${input.id}Feedback`
    if (!document.getElementById(feedbackID)) {
      continue
    }

    const invalid =
      !input.validity.valid || input.classList.contains('is-invalid')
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
