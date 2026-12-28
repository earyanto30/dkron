import { useState } from 'react';
import { useNotify, useRefresh, Button, useRecordContext } from 'react-admin';
import { apiUrl, httpClient } from '../dataProvider';
import RunIcon from '@mui/icons-material/PlayArrow';

const RunButton = () => {
    const record = useRecordContext();
    const refresh = useRefresh();
    const notify = useNotify();
    const [loading, setLoading] = useState(false);
    const handleClick = () => {
        if (!record) return;
        setLoading(true);
        // The request lasts as long as the job, so after a while it's just running
        let started = false;
        const timer = setTimeout(() => {
            started = true;
            setLoading(false);
            notify('Job started. See its output in Executions');
            refresh();
        }, 1500);
        httpClient(`${apiUrl}/jobs/${record.id}`, { method: 'POST' })
            .then(() => {
                if (!started) notify('Job finished');
            })
            .catch((e) => {
                // A proxy can close a long request, the job goes on
                if (!started) notify(e.message, { type: 'error' });
            })
            .finally(() => {
                clearTimeout(timer);
                setLoading(false);
                refresh();
            });
    };
    return (
        <Button 
            label="Run"
            onClick={handleClick}
            disabled={loading}
        >
            <RunIcon/>
        </Button>
    );
};

export default RunButton;
