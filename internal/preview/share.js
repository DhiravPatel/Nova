(() => {
  const field = document.getElementById('token');
  const found = /^#([A-Za-z0-9_-]{43})$/.exec(location.hash);
  if (found) field.value = found[1];
  // The secret does not stay in the address, where a screen photo would show it.
  if (location.hash) history.replaceState(null, '', location.pathname);
  if (!field.value) {
    document.getElementById('missing').hidden = false;
    document.querySelector('button').disabled = true;
  }
})();
