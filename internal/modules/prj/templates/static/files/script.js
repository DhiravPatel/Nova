const now = document.querySelector('#now');
const show = () => {
  now.textContent = new Date().toLocaleTimeString();
};
show();
setInterval(show, 1000);
