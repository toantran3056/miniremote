import { render } from 'preact';
import { App } from '../app';

// Keep viewer.html working seamlessly by rendering the main MiniRemote Controller app.
render(<App />, document.getElementById('app')!);
