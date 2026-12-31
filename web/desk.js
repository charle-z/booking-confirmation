'use strict'

const byId = id => document.getElementById(id)
const form = byId('booking'), guest = byId('guest'), ref = byId('ref')
const controls = byId('controls'), online = byId('online'), drop = byId('drop')
const notice = byId('notice'), signal = byId('signal')
const submit = byId('create'), cancel = byId('cancel')
let editing = null
let revision = 0, timer, lastRows, lastMessages

function element(tag, text) {
  const node = document.createElement(tag)
  node.textContent = text
  return node
}

async function request(path, method = 'GET', data) {
  const response = await fetch(path, {
    method, signal: AbortSignal.timeout(6000),
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(data)
  })
  if (!response.ok) {
    if (response.status === 400) throw Error('Check the reservation ID and contact.', {cause: 400})
    if ([409, 503].includes(response.status)) throw Error((await response.json()).error)
    throw Error('Could not save this change. Use the same reservation ID when retrying.')
  }
  return response.json()
}

function editContact(row) {
  editing = row
  ref.readOnly = !!row
  cancel.hidden = !row
  submit.firstChild.textContent = row ? 'Save contact ' : 'Create booking '
}

function showHistory(rows) {
  const key = JSON.stringify(rows)
  if (key === lastRows) return
  lastRows = key
  const list = byId('history')
  const focused = list.contains(document.activeElement) ? document.activeElement.dataset.id : null
  const buttons = rows.map(row => {
    const button = element('button', '')
    button.className = 'row'
    button.dataset.id = row.reservationId
    const name = element('span', row.reservationId)
    name.append(element('small', row.guest))
    const state = element('span', row.confirmed ? 'Confirmed' : row.received ? 'Awaiting receipt' : 'Pending')
    if (!row.confirmed) state.className = 'wait'
    if (!row.received) {
      const edit = element('small', 'Edit contact')
      edit.className = 'edit'
      name.append(edit)
    }
    if (row.attempts) {
      const attempts = element('small', `${row.attempts} attempt${row.attempts === 1 ? '' : 's'}`)
      attempts.title = 'Delivery attempts since the server started'
      state.append(attempts)
    }
    button.append(name, state)
    button.onclick = () => {
      guest.value = row.guest
      ref.value = row.reservationId
      editContact(row.received ? null : row)
      selectGuest()
      if (editing) guest.select()
    }
    return button
  })
  list.replaceChildren(...buttons)
  if (!rows.length) list.append(element('p', 'No bookings yet'))
  if (focused) buttons.find(b => b.dataset.id === focused)?.focus({preventScroll:true})
}

function showDevice(device) {
  online.checked = !device.offline
  drop.checked = device.dropNextAck
  byId('connection').textContent = online.checked ? 'Online' : 'Offline'
  controls.disabled = false
  const messages = device.messages.sort((a, b) =>
    Number(b.reservationId === ref.value) - Number(a.reservationId === ref.value) ||
    b.reservationId.localeCompare(a.reservationId))
  const key = JSON.stringify(messages)
  if (key === lastMessages) return
  lastMessages = key
  const inbox = byId('messages')
  if (!messages.length) {
    inbox.replaceChildren(byId('empty').content.cloneNode(true))
    return
  }
  const active = document.activeElement?.getAttribute('href')
  const tickets = messages.map(m => {
    const link = element('a', '')
    link.className = 'ticket'
    link.href = '/' + m.confirmationCode
    link.target = '_blank'
    link.rel = 'noopener'
    link.append(element('small', 'Reservation ' + m.reservationId),
      element('strong', m.confirmationCode), element('span', 'View booking ↗'))
    return link
  })
  inbox.replaceChildren(...tickets)
  if (messages[0].reservationId === ref.value && !active) inbox.scrollTop = 0
  if (active) tickets.find(t => t.getAttribute('href') === active)?.focus({preventScroll:true})
}

function selectGuest() {
  notice.textContent = ''
  signal.textContent = ''
  const sms = /^\+[1-9]\d{6,14}$/.test(guest.value)
  const email = /^[^\s@/?#]+@[^\s@/?#]+$/.test(guest.value)
  guest.setCustomValidity(sms || email ? '' : 'Enter an email or a number like +12025550123.')
  byId('address').textContent = sms ? 'SMS · ' + guest.value : email ? 'Email · ' + guest.value : 'Enter an email or phone number'
  byId('messages').replaceChildren()
  lastMessages = null
  controls.disabled = true
  revision++
  clearTimeout(timer)
  timer = setTimeout(refresh, 180)
}

async function refresh(change) {
  const mine = ++revision
  clearTimeout(timer)
  let delay = 4000
  try {
    const path = '/devices/' + encodeURIComponent(guest.value)
    const [rows,device] = await Promise.all([
      request('/desk'), guest.validity.valid ? request(path, change ? 'PUT' : 'GET', change) : null
    ])
    if (mine !== revision) return
    signal.textContent = ''
    showHistory(rows)
    if (device) showDevice(device)
    if (rows.some(r => !r.confirmed)) delay = 600
  } catch (err) {
    if (mine !== revision) return
    if (err.cause === 400) {
      guest.setCustomValidity('Check the contact details.')
      signal.textContent = 'Check the contact details.'
      return
    }
    signal.textContent = 'Could not refresh the front desk. Reconnecting…'
    controls.disabled = true
  } finally {
    if (mine === revision) timer = setTimeout(refresh, delay)
  }
}

guest.oninput = selectGuest
cancel.onclick = () => {
  guest.value = editing.guest
  editContact(null)
  selectGuest()
  ref.focus()
}
ref.oninput = () => { notice.textContent = '' }
controls.onchange = async () => {
  const focused = document.activeElement
  controls.disabled = true
  submit.disabled = true
  await refresh({offline: !online.checked, dropNextAck: drop.checked})
  submit.disabled = false
  if (document.activeElement === document.body && controls.contains(focused)) focused.focus({preventScroll:true})
}
form.onsubmit = async event => {
  event.preventDefault()
  const data = {reservationId:ref.value, guest:guest.value}
  const edit = editing
  if (submit.disabled) return
  submit.disabled = cancel.disabled = guest.readOnly = ref.readOnly = true
  byId('history').inert = controls.inert = true
  notice.textContent = ''
  notice.className = ''
  try {
    const result = edit
      ? await request('/bookings/' + edit.reservationId + '/contact', 'PUT', {guest:data.guest, version:edit.version})
      : await request('/bookings', 'POST', data)
    editContact(null)
    notice.textContent = edit ? `Contact saved for ${data.reservationId}.` :
      result.status === 'accepted' ? `${data.reservationId} saved.` : `${data.reservationId} was already booked.`
  } catch (err) {
    notice.className = 'error'
    notice.textContent = err instanceof TypeError || err.name === 'TimeoutError'
      ? 'Could not confirm the change. Check the booking before retrying.' : err.message
  } finally {
    ref.readOnly = !!editing
    byId('history').inert = controls.inert = false
    submit.disabled = cancel.disabled = guest.readOnly = false
    await refresh()
  }
}
selectGuest()
