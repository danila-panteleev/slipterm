import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App';
import { initTokenFromURL } from './auth';
import './styles.css';

initTokenFromURL();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
