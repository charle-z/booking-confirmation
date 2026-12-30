'use strict'

const byId = id => document.getElementById(id)
const form = byId('booking'), guest = byId('guest'), ref = byId('ref')
const controls = byId('controls'), online = byId('online'), drop = byId('drop')
const notice = byId('notice'), signal = byId('signal')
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
    if (response.status === 409) throw Error('That ID belongs to another guest. Choose a different ID.')
    if (response.status === 400) throw Error('Check the reservation ID and guest email.', {cause: 400})
    if (response.status === 503) throw Error((await response.json()).error)
    throw Error('Could not save this change. Use the same reservation ID when retrying.')
  }
  return response.json()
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
    const state = element('span', row.confirmed ? 'Confirmed' : 'Awaiting receipt')
    if (!row.confirmed) state.className = 'wait'
    if (row.attempts) {
      const attempts = element('small', `${row.attempts} attempt${row.attempts === 1 ? '' : 's'}`)
      attempts.title = 'Delivery attempts since the server started'
      state.append(attempts)
    }
    button.append(name, state)
    button.onclick = () => {
      guest.value = row.guest
      ref.value = row.reservationId
      selectGuest()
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
  guest.setCustomValidity(/[\/?#]/.test(guest.value) ? 'Use an email without /, ? or #.' : '')
  byId('address').textContent = guest.value || 'Enter a guest email'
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
      guest.setCustomValidity('Check the email address.')
      signal.textContent = 'Check the email address.'
      return
    }
    signal.textContent = 'Could not refresh the front desk. Reconnecting…'
    controls.disabled = true
  } finally {
    if (mine === revision) timer = setTimeout(refresh, delay)
  }
}

guest.oninput = selectGuest
ref.oninput = () => { notice.textContent = '' }
controls.onchange = async () => {
  const focused = document.activeElement
  controls.disabled = true
  byId('create').disabled = true
  await refresh({offline: !online.checked, dropNextAck: drop.checked})
  byId('create').disabled = false
  if (document.activeElement === document.body && controls.contains(focused)) focused.focus({preventScroll:true})
}
form.onsubmit = async event => {
  event.preventDefault()
  const data = {reservationId:ref.value, guest:guest.value}
  const button = byId('create')
  if (button.disabled) return
  button.disabled = true
  notice.textContent = ''
  notice.className = ''
  try {
    const result = await request('/bookings', 'POST', data)
    if (ref.value !== data.reservationId || guest.value !== data.guest) return
    notice.textContent = result.status === 'accepted' ? `${data.reservationId} saved.` : `${data.reservationId} was already booked.`
    await refresh()
  } catch (err) {
    if (ref.value !== data.reservationId || guest.value !== data.guest) return
    notice.className = 'error'
    notice.textContent = err instanceof TypeError || err.name === 'TimeoutError'
      ? 'Could not confirm the booking. Retry with the same ID.' : err.message
  } finally {
    button.disabled = false
  }
}
selectGuest()
