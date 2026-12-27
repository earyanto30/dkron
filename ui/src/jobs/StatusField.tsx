import SuccessIcon from '@mui/icons-material/CheckCircle';
import FailedIcon from '@mui/icons-material/Cancel';
import PartialIcon from '@mui/icons-material/Error';
import UntriggeredIcon from '@mui/icons-material/Schedule';
import { Chip, alpha } from '@mui/material';
import { useRecordContext } from 'react-admin';

const statuses: Record<string, { icon: typeof SuccessIcon; label: string; color: string }> = {
    success: { icon: SuccessIcon, label: 'Success', color: '#276749' },
    failed: { icon: FailedIcon, label: 'Failed', color: '#c53030' },
    partially_failed: { icon: PartialIcon, label: 'Partly failed', color: '#975a16' },
};
const notRun = { icon: UntriggeredIcon, label: 'Not run yet', color: '#4a5568' };

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const StatusField = (_props: { label?: string }) => {
    const record = useRecordContext();
    if (!record) return null;
    const { icon: Icon, label, color } = statuses[record.status] ?? notRun;
    return (
        <Chip
            icon={<Icon sx={{ fontSize: 16 }} />}
            label={label}
            size="small"
            sx={{
                width: 'fit-content',
                backgroundColor: alpha(color, 0.1),
                color,
                fontWeight: 500,
                fontSize: '0.75rem',
                height: 24,
                '& .MuiChip-icon': { color },
            }}
        />
    );
};

export default StatusField;
