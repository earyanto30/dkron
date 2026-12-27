import { useState } from 'react';
import {
    useNotify,
    Button,
    useUnselectAll,
    useRefresh,
    useListContext,
} from 'react-admin';
import { apiUrl, httpClient } from '../dataProvider';
import PauseIcon from '@mui/icons-material/Pause';

const BulkToggleButton = ({...props}: any) => {
    const notify = useNotify();
    const refresh = useRefresh();
    const unselectAll = useUnselectAll('jobs');
    const { selectedIds } = useListContext();
    const [loading, setLoading] = useState(false);
    const toggleMany = () => {
        for(let id of selectedIds) {
            setLoading(true);
            httpClient(`${apiUrl}/jobs/${id}/toggle`, { method: 'POST' })
                .then(() => {
                    notify('Jobs changed');
                })
                .catch((e) => {
                    notify(`${id}: ${e.message}`, { type: 'error' });
                })
                .finally(() => {
                    setLoading(false);
                    refresh();
                });
        }
        unselectAll();
    };
    return (
        <Button 
            label="Enable/disable"
            title='Enable the disabled jobs, and disable the others'
            onClick={toggleMany}
            disabled={loading}
        >
            <PauseIcon />
        </Button>
    );
};

export default BulkToggleButton;
