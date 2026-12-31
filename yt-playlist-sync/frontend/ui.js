// The Material 3 Expressive components the page uses.
import '@m3e/web/theme';
import '@m3e/web/app-bar';
import '@m3e/web/button';
import '@m3e/web/icon-button';
import '@m3e/web/card';
import '@m3e/web/chips';
import '@m3e/web/dialog';
import '@m3e/web/form-field';
import '@m3e/web/text-field';
import '@m3e/web/textarea';
import '@m3e/web/dropdown';
import '@m3e/web/option';
import '@m3e/web/switch';
import '@m3e/web/heading';
import '@m3e/web/progress-indicator';
import '@m3e/web/loading-indicator';
import { M3eSnackbar } from '@m3e/web/snackbar';

window.notify = (message, duration) => M3eSnackbar.open(message, true, { duration });
