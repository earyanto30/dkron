import { useState } from 'react';
import { useNotify, useRefresh, Button, useRecordContext } from 'react-admin';
import { apiUrl, httpClient } from '../dataProvider';
import PauseIcon from '@mui/icons-material/Pause';
import EnableIcon from '@mui/icons-material/PowerSettingsNew';

const ToggleButton = () => {
    const record = useRecordContext();
    const refresh = useRefresh();
    const notify = useNotify();
    const [loading, setLoading] = useState(false);
    const handleClick = () => {
        if (!record) return;
        setLoading(true);
        httpClient(`${apiUrl}/jobs/${record.id}/toggle`, { method: 'POST' }) 
            .then(() => {
                notify(record.disabled ? 'Job enabled' : 'Job disabled');
                refresh();
            })
            .catch((e) => {
                notify(e.message, { type: 'error' });
            })
            .finally(() => {
                setLoading(false);
            });
    };
    return (
        <Button 
            label={record?.disabled ? 'Enable' : 'Disable'}
            onClick={handleClick}
            disabled={loading}
        >
            {record?.disabled ? <EnableIcon /> : <PauseIcon />}
        </Button>
    );
};

export default ToggleButton;
